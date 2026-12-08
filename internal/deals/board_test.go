package deals_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"FlexCRM-Backend/internal/deals"
	"FlexCRM-Backend/internal/routers"
	"FlexCRM-Backend/internal/token"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDealsBoardPostgres(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "deals_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	migrations, err := filepath.Glob("../../migrations/*.up.sql")
	if err != nil || len(migrations) == 0 {
		t.Fatalf("migrations: %v", err)
	}
	for _, name := range migrations {
		sql, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(sql))
	}

	company, foreignCompany, user, foreignUser := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, pair := range [][2]uuid.UUID{{company, user}, {foreignCompany, foreignUser}} {
		exec(`INSERT INTO companies(id,name,created_at,updated_at) VALUES($1,'CRM',NOW(),NOW())`, pair[0])
		exec(`INSERT INTO users(id,company_id,email,password_hash,first_name,role,created_at,updated_at)
			VALUES($1,$2,$3,'unused','Alex','ADMIN',NOW(),NOW())`, pair[1], pair[0], pair[1].String()+"@example.com")
	}

	manager := token.NewTokenManager("test-only-secret")
	mux := http.NewServeMux()
	routers.SetupRouter(mux, routers.Dependencies{
		DealsHandler: deals.NewHandler(deals.NewService(deals.NewRepository(pool))),
		Tokenmanager: manager,
	})
	cookie, err := manager.CreateToken(user, company, "ADMIN", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	get := func(path, accessToken string, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if accessToken != "" {
			req.AddCookie(&http.Cookie{Name: "access-token", Value: accessToken})
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != wantStatus {
			t.Fatalf("status %d, want %d: %s", res.Code, wantStatus, res.Body)
		}
		return res
	}
	get("/api/deals/", "", http.StatusUnauthorized)
	get("/api/deals/", "invalid", http.StatusUnauthorized)
	if body := strings.TrimSpace(get("/api/deals/", cookie, http.StatusOK).Body.String()); body != `{"pipelines":[]}` {
		t.Fatalf("empty board: %s", body)
	}

	pipeline, emptyPipeline, inactivePipeline, foreignPipeline := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO pipelines(id,company_id,name,is_active,created_at,updated_at)
		VALUES($1,$5,'Board',TRUE,NOW(),NOW()),($2,$5,'Empty',TRUE,NOW(),NOW()),
		      ($3,$5,'Inactive',FALSE,NOW(),NOW()),($4,$6,'Foreign',TRUE,NOW(),NOW())`,
		pipeline, emptyPipeline, inactivePipeline, foreignPipeline, company, foreignCompany)
	firstStage, emptyStage := uuid.New(), uuid.New()
	exec(`INSERT INTO pipeline_stages(id,pipeline_id,name,position,stage_type,created_at,updated_at)
		VALUES($1,$3,'Later',2,'OPEN',NOW(),NOW()),($2,$3,'First',0,'OPEN',NOW(),NOW())`, emptyStage, firstStage, pipeline)

	person, companyClient, foreignClient := uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO clients(id,company_id,created_by,client_type,first_name,last_name,company_name,created_at,updated_at)
		VALUES($1,$4,$6,'PERSON','Ivan','Petrov',NULL,NOW(),NOW()),
		      ($2,$4,$6,'COMPANY',NULL,NULL,'Company',NOW(),NOW()),
		      ($3,$5,$7,'COMPANY',NULL,NULL,'Foreign',NOW(),NOW())`,
		person, companyClient, foreignClient, company, foreignCompany, user, foreignUser)
	exec(`INSERT INTO deals(company_id,client_id,pipeline_id,stage_id,responsible_user_id,created_by,title,amount,created_at,updated_at)
		VALUES($1,$3,$6,$7,$9,$8,'Person deal',120.25,NOW(),NOW()),
		      ($1,$4,$6,$7,$8,$8,'Company deal',NULL,NOW()-INTERVAL '1 day',NOW()),
		      ($2,$5,$6,$7,$9,$9,'Foreign deal',NULL,NOW(),NOW()),
		      ($1,$5,$6,$7,NULL,$8,'Foreign client',NULL,NOW(),NOW())`,
		company, foreignCompany, person, companyClient, foreignClient, pipeline, firstStage, user, foreignUser)

	res := get("/api/deals", cookie, http.StatusOK)
	var board deals.BoardResponse
	if err := json.Unmarshal(res.Body.Bytes(), &board); err != nil {
		t.Fatal(err)
	}
	if len(board.Pipelines) != 2 || board.Pipelines[0].ID != pipeline || board.Pipelines[1].ID != emptyPipeline ||
		board.Pipelines[1].Stages == nil || len(board.Pipelines[1].Stages) != 0 || board.Pipelines[1].DealCount != 0 {
		t.Fatalf("pipelines: %+v", board.Pipelines)
	}
	active := board.Pipelines[0]
	if active.DealCount != 2 || len(active.Stages) != 2 || active.Stages[0].ID != firstStage ||
		active.Stages[0].Position != 0 || active.Stages[1].ID != emptyStage ||
		active.Stages[1].DealCount != 0 || active.Stages[1].Deals == nil || len(active.Stages[1].Deals) != 0 {
		t.Fatalf("stages: %+v", active)
	}
	stage := active.Stages[0]
	if stage.DealCount != 2 || len(stage.Deals) != 2 {
		t.Fatalf("deals: %+v", stage)
	}
	personDeal, companyDeal := stage.Deals[0], stage.Deals[1]
	if personDeal.Client.ID != person || personDeal.Client.ClientType != "PERSON" || personDeal.Client.CompanyName != nil ||
		personDeal.Amount == nil || *personDeal.Amount != 120.25 || personDeal.Currency != "RUB" ||
		personDeal.ResponsibleUserName != nil {
		t.Fatalf("person deal: %+v", personDeal)
	}
	if companyDeal.Client.ID != companyClient || companyDeal.Client.ClientType != "COMPANY" ||
		companyDeal.Client.CompanyName == nil || *companyDeal.Client.CompanyName != "Company" ||
		companyDeal.Client.FirstName != nil || companyDeal.Client.LastName != nil || companyDeal.Amount != nil ||
		companyDeal.ResponsibleUserName == nil || *companyDeal.ResponsibleUserName != "Alex" {
		t.Fatalf("company deal: %+v", companyDeal)
	}
}
