package deals_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"FlexCRM-Backend/internal/clients"
	"FlexCRM-Backend/internal/deals"
	"FlexCRM-Backend/internal/pipelines"
	"FlexCRM-Backend/internal/routers"
	"FlexCRM-Backend/internal/token"
	"FlexCRM-Backend/internal/users"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDealsPostgres(t *testing.T) {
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
		DealsHandler:     deals.NewHandler(deals.NewService(deals.NewRepository(pool))),
		Tokenmanager:     manager,
		ClientsHandler:   clients.NewHandler(clients.NewService(clients.NewRepository(pool))),
		PipelinesHandler: pipelines.NewHandler(pipelines.NewService(pipelines.NewRepository(pool))),
		UsersHandler:     users.NewHandler(users.NewService(users.NewRepository(pool))),
	})
	cookie, err := manager.CreateToken(user, company, "ADMIN", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body, accessToken string, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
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
	get := func(path, accessToken string, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		return request(http.MethodGet, path, "", accessToken, wantStatus)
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

	var inactiveUser uuid.UUID
	{
		get("/api/pipelines/", cookie, http.StatusOK)
		stagesPath := "/api/pipelines/" + pipeline.String() + "/stages/"
		var stages []pipelines.Stage
		if err := json.Unmarshal(get(stagesPath, cookie, http.StatusOK).Body.Bytes(), &stages); err != nil {
			t.Fatal(err)
		}
		if len(stages) != 2 || stages[0].ID != firstStage || stages[0].PipelineID != pipeline {
			t.Fatalf("pipeline stages: %+v", stages)
		}
		get("/api/pipelines/"+foreignPipeline.String()+"/stages/", cookie, http.StatusNotFound)
		if body := strings.TrimSpace(get("/api/pipelines/"+emptyPipeline.String()+"/stages/", cookie, http.StatusOK).Body.String()); body != "[]" {
			t.Fatalf("empty stages: %s", body)
		}

		employee := request(http.MethodPost, "/api/users", `{"first_name":"Sam","email":"sam@example.com","password":"test-password","role":"EMPLOYEE"}`, cookie, http.StatusCreated)
		var created users.User
		if err := json.Unmarshal(employee.Body.Bytes(), &created); err != nil || created.ID == uuid.Nil {
			t.Fatalf("created user: %s (%v)", employee.Body, err)
		}
		inactiveUser = created.ID
		request(http.MethodPatch, "/api/deals/"+companyDeal.ID.String(),
			fmt.Sprintf(`{"responsible_user_id":%q}`, inactiveUser), cookie, http.StatusOK)
		employeePath := "/api/users/" + created.ID.String()
		request(http.MethodPatch, employeePath, `{"firstName":"Samuel","isActive":false}`, cookie, http.StatusOK)
		get(employeePath, cookie, http.StatusOK)
		get("/api/users/"+foreignUser.String(), cookie, http.StatusNotFound)
		var records []users.User
		if err := json.Unmarshal(get("/api/users/", cookie, http.StatusOK).Body.Bytes(), &records); err != nil {
			t.Fatal(err)
		}
		if len(records) != 2 || records[1].ID != created.ID || records[1].Is_active ||
			records[1].First_Name != "Samuel" || records[1].Email != "sam@example.com" {
			t.Fatalf("user records: %+v", records)
		}
		var options []clients.User
		if err := json.Unmarshal(get("/api/users/options/", cookie, http.StatusOK).Body.Bytes(), &options); err != nil {
			t.Fatal(err)
		}
		if len(options) != 1 || options[0].ID != user {
			t.Fatalf("user options: %+v", options)
		}
	}

	{
		payload := func(selectedPipeline, responsibleUser uuid.UUID) string {
			return fmt.Sprintf(`{"title":"New deal","pipeline_id":%q,"stage_id":%q,"client_id":%q,"responsible_user_id":%q,"amount":0,"currency":"RUB"}`,
				selectedPipeline, firstStage, person, responsibleUser)
		}
		request(http.MethodPost, "/api/deals/", payload(pipeline, user), "", http.StatusUnauthorized)
		request(http.MethodPost, "/api/deals/", `{"title":"Missing fields"}`, cookie, http.StatusBadRequest)
		request(http.MethodPost, "/api/deals/", payload(emptyPipeline, user), cookie, http.StatusNotFound)
		request(http.MethodPost, "/api/deals/", payload(pipeline, inactiveUser), cookie, http.StatusNotFound)
		res := request(http.MethodPost, "/api/deals/", payload(pipeline, user), cookie, http.StatusCreated)
		var created deals.CreateDealResponse
		if err := json.Unmarshal(res.Body.Bytes(), &created); err != nil {
			t.Fatal(err)
		}
		if created.ID == uuid.Nil || created.CreatedAt.IsZero() || created.PipelineID != pipeline ||
			created.StageID != firstStage || created.Amount != 0 || strings.Contains(res.Body.String(), "updated_at") {
			t.Fatalf("created deal: %s", res.Body)
		}
		request(http.MethodDelete, "/api/deals/"+created.ID.String(), "", cookie, http.StatusNoContent)
	}

	dealPath := "/api/deals/" + personDeal.ID.String()
	stagePath := dealPath + "/stage"
	patch := func(path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return request(http.MethodPatch, path, body, cookie, status)
	}
	decodeDeal := func(res *httptest.ResponseRecorder) deals.MutationResponse {
		t.Helper()
		var deal deals.MutationResponse
		if err := json.Unmarshal(res.Body.Bytes(), &deal); err != nil {
			t.Fatal(err)
		}
		return deal
	}
	request(http.MethodPatch, dealPath, `{"title":"Updated"}`, "", http.StatusUnauthorized)
	request(http.MethodDelete, dealPath, "", "", http.StatusUnauthorized)
	patch("/api/deals/invalid", `{"title":"Updated"}`, http.StatusBadRequest)
	for _, invalid := range []string{
		`{}`, `{"title":null}`, `{"client_id":null}`, `{"currency":"usd"}`, `{"amount":-1}`,
		`{"amount":12.345}`, `{"company_id":null}`, `{"title":"Updated"} {}`,
	} {
		patch(dealPath, invalid, http.StatusBadRequest)
	}
	patch(dealPath, `{"title":"Should not be saved","client_id":"`+foreignClient.String()+`"}`, http.StatusNotFound)
	patch(dealPath, `{"responsible_user_id":"`+foreignUser.String()+`"}`, http.StatusNotFound)
	patch(dealPath, fmt.Sprintf(`{"title":"Should not be saved","responsible_user_id":%q}`, inactiveUser), http.StatusNotFound)

	historical := decodeDeal(patch("/api/deals/"+companyDeal.ID.String(), `{"description":"Follow up"}`, http.StatusOK))
	if historical.ResponsibleUserID == nil || *historical.ResponsibleUserID != inactiveUser {
		t.Fatalf("historical deal: %+v", historical)
	}

	otherCookie, err := manager.CreateToken(foreignUser, foreignCompany, "ADMIN", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	request(http.MethodPatch, dealPath, `{"title":"Forbidden"}`, otherCookie, http.StatusNotFound)
	request(http.MethodPatch, stagePath, `{"stage_id":"`+emptyStage.String()+`"}`, otherCookie, http.StatusNotFound)
	request(http.MethodDelete, dealPath, "", otherCookie, http.StatusNotFound)

	updated := decodeDeal(patch(dealPath, `{"amount":0,"description":"Follow up","currency":"USD",
		"expected_close_at":"2026-12-10T12:30:00Z","client_id":"`+companyClient.String()+`",
		"responsible_user_id":"`+user.String()+`"}`, http.StatusOK))
	if updated.ID != personDeal.ID || updated.Title != personDeal.Title ||
		updated.Amount == nil || *updated.Amount != 0 || updated.Currency != "USD" ||
		updated.Description == nil || *updated.Description != "Follow up" ||
		updated.ExpectedCloseAt == nil || !updated.ExpectedCloseAt.Equal(time.Date(2026, 12, 10, 12, 30, 0, 0, time.UTC)) ||
		updated.ClientID != companyClient || updated.ResponsibleUserID == nil || *updated.ResponsibleUserID != user ||
		updated.PipelineID != pipeline || updated.StageID != firstStage || updated.UpdatedAt.IsZero() {
		t.Fatalf("edited deal: %+v", updated)
	}

	updated = decodeDeal(patch(dealPath, `{"title":"Updated","description":null,"amount":null,
		"expected_close_at":null,"responsible_user_id":null}`, http.StatusOK))
	if updated.Title != "Updated" || updated.Description != nil || updated.Amount != nil ||
		updated.ExpectedCloseAt != nil || updated.ResponsibleUserID != nil || updated.ClientID != companyClient {
		t.Fatalf("nullable fields: %+v", updated)
	}
	otherStage := uuid.New()
	exec(`INSERT INTO pipeline_stages(id,pipeline_id,name,position,stage_type,created_at,updated_at)
		VALUES($1,$2,'Elsewhere',1,'OPEN',NOW(),NOW())`, otherStage, emptyPipeline)
	patch(stagePath, `{"stage_id":"`+otherStage.String()+`"}`, http.StatusNotFound)
	patch(stagePath, `{"stage_id":null}`, http.StatusBadRequest)
	moved := decodeDeal(patch(stagePath+"/", `{"stage_id":"`+emptyStage.String()+`"}`, http.StatusOK))
	if moved.StageID != emptyStage || moved.PipelineID != pipeline || moved.Title != "Updated" {
		t.Fatalf("moved deal: %+v", moved)
	}

	taskID, commentID := uuid.New(), uuid.New()
	exec(`INSERT INTO tasks(id,company_id,created_by,deal_id,title,status,priority,created_at,updated_at)
		VALUES($1,$2,$3,$4,'Follow up','OPEN','HIGH',NOW(),NOW())`, taskID, company, user, personDeal.ID)
	exec(`INSERT INTO comments(id,company_id,author_id,deal_id,text,created_at,updated_at)
		VALUES($1,$2,$3,$4,'Comment',NOW(),NOW())`, commentID, company, user, personDeal.ID)
	commentExists := func() bool {
		t.Helper()
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM comments WHERE id = $1)`, commentID).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}
	conflict := request(http.MethodDelete, dealPath, "", cookie, http.StatusConflict)
	if !strings.Contains(conflict.Body.String(), "DEAL_HAS_LINKED_TASKS") || !commentExists() {
		t.Fatalf("delete conflict: %s", conflict.Body)
	}

	boardAfter := func() deals.BoardPipeline {
		t.Helper()
		var data deals.BoardResponse
		res := get("/api/deals/", cookie, http.StatusOK)
		if err := json.Unmarshal(res.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return data.Pipelines[0]
	}
	afterMove := boardAfter()
	if afterMove.DealCount != 2 || afterMove.Stages[0].DealCount != 1 || afterMove.Stages[1].DealCount != 1 ||
		afterMove.Stages[1].Deals[0].ID != personDeal.ID {
		t.Fatalf("board after move and blocked delete: %+v", afterMove)
	}
	historicalOnBoard := afterMove.Stages[0].Deals[0]
	if historicalOnBoard.ID != companyDeal.ID || historicalOnBoard.ResponsibleUserName == nil ||
		*historicalOnBoard.ResponsibleUserName != "Samuel" {
		t.Fatalf("historical deal on board: %+v", historicalOnBoard)
	}
	exec(`DELETE FROM tasks WHERE id=$1`, taskID)
	deleted := request(http.MethodDelete, dealPath, "", cookie, http.StatusNoContent)
	if deleted.Body.Len() != 0 {
		t.Fatalf("delete response body: %s", deleted.Body)
	}
	request(http.MethodDelete, dealPath, "", cookie, http.StatusNotFound)
	afterDelete := boardAfter()
	if afterDelete.DealCount != 1 || afterDelete.Stages[1].DealCount != 0 {
		t.Fatalf("board after delete: %+v", afterDelete)
	}
	if commentExists() {
		t.Fatal("comment remains after deal deletion")
	}
}
