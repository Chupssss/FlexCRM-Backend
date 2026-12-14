package billing_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"FlexCRM-Backend/internal/clients"
	"FlexCRM-Backend/internal/routers"
	"FlexCRM-Backend/internal/token"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Проверяем общую квоту на карточки и контакты через оба варианта маршрута.
func TestBillingAccessAndContacts(t *testing.T) {
	dsn := os.Getenv("BILLING_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set BILLING_TEST_DATABASE_URL for PostgreSQL integration test")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "billing_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA " + schema)
	defer exec("DROP SCHEMA " + schema + " CASCADE")
	files, err := filepath.Glob("../../migrations/*.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(b))
	}
	company, admin, employee, client := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec("INSERT INTO companies(id,name,created_at,updated_at) VALUES($1,'CRM',now(),now())", company)
	exec(`INSERT INTO users(id,company_id,email,password_hash,first_name,role,created_at,updated_at)
 VALUES($1,$3,'admin@example.org','x','A','ADMIN',now(),now()),($2,$3,'staff@example.org','x','B','EMPLOYEE',now(),now())`, admin, employee, company)
	exec("INSERT INTO billing_subscriptions(company_id) VALUES($1)", company)
	exec("UPDATE billing_plans SET clients_limit=2 WHERE code='TEAM'")
	tm := token.NewTokenManager(uuid.NewString())
	mux := http.NewServeMux()
	routers.SetupRouter(mux, routers.Dependencies{Pool: pool, Tokenmanager: tm, ClientsHandler: clients.NewHandler(clients.NewService(clients.NewRepository(pool)))})
	check := func(user uuid.UUID, method, path, body string, want int, fragment string) {
		t.Helper()
		role := "ADMIN"
		if user == employee {
			role = "EMPLOYEE"
		}
		jwt, err := tm.CreateToken(user, company, role, time.Now().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: "access-token", Value: jwt})
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", uuid.NewString())
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want || !strings.Contains(w.Body.String(), fragment) {
			t.Fatalf("%s %s: got %d %s, want %d %s", method, path, w.Code, w.Body, want, fragment)
		}
	}
	check(admin, "GET", "/api/clients", "", 403, "SUBSCRIPTION_REQUIRED")
	check(employee, "POST", "/api/v1/billing/trial", "", 403, "SUBSCRIPTION_ADMIN_REQUIRED")
	check(admin, "POST", "/api/v1/billing/trial", "", 200, "TRIAL")
	check(admin, "POST", "/api/v1/billing/trial", "", 409, "TRIAL_ALREADY_USED")
	exec(`INSERT INTO clients(id,company_id,created_by,client_type,company_name,created_at,updated_at)
 VALUES($1,$2,$3,'COMPANY','CRM',now(),now())`, client, company, admin)
	path := "/clients/" + client.String() + "/contacts"
	check(employee, "POST", "/api"+path, `{"first_name":"Ivan"}`, 403, "FORBIDDEN")
	check(admin, "POST", "/api"+path, `{"first_name":"Ivan"}`, 201, "Ivan")
	check(admin, "POST", "/api"+path+"/", `{"first_name":"Anna"}`, 409, "CLIENT_LIMIT_EXCEEDED")
	exec("UPDATE billing_periods SET starts_at=now()-interval '336 hours',cycle_start=now()-interval '336 hours',ends_at=now()")
	check(employee, "GET", "/api"+path, "", 403, "SUBSCRIPTION_EXPIRED")
	check(admin, "GET", "/api"+path+"/", "", 403, "SUBSCRIPTION_EXPIRED")
	check(employee, "GET", "/api/v1/billing/access", "", 200, "EXPIRED")
}
