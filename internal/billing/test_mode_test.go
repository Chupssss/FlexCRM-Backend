package billing

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"FlexCRM-Backend/internal/token"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Запускать только на тестовой базе с применёнными миграциями.
func TestLocalTrialPaymentWorkflow(t *testing.T) {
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
	t.Setenv("APP_ENV", "local")
	t.Setenv("BASE_URL", "127.0.0.1:8080")
	t.Setenv("BILLING_TEST_PAYMENTS", "true")
	tm := token.NewTokenManager(uuid.NewString())
	mux := http.NewServeMux()
	NewHandler(NewService(NewRepository(pool))).Register(mux, tm)
	setup := func() (uuid.UUID, uuid.UUID) {
		company, user := uuid.New(), uuid.New()
		exec("INSERT INTO companies(id,name,created_at,updated_at) VALUES($1,'Local test',now(),now())", company)
		exec("INSERT INTO users(id,company_id,email,first_name,password_hash,role,created_at,updated_at) VALUES($1,$2,$3,'Owner','x','ADMIN',now(),now())", user, company, user.String()+"@test.invalid")
		exec("INSERT INTO billing_subscriptions(company_id) VALUES($1)", company)
		return company, user
	}
	company, admin := setup()
	call := func(user, company uuid.UUID, method, path, body, key string, want int) map[string]any {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/billing/"+path, strings.NewReader(body))
		jwt, e := tm.CreateToken(user, company, "ADMIN", time.Now().Add(time.Hour))
		if e != nil {
			t.Fatal(e)
		}
		r.AddCookie(&http.Cookie{Name: "access-token", Value: jwt})
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s got %d %s, want %d", method, path, w.Code, w.Body, want)
		}
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	cmd := func(path, body string, want int) map[string]any {
		return call(admin, company, "POST", path, body, uuid.NewString(), want)
	}
	cmd("trial", "", 200)
	for _, mode := range []struct{ name, value string }{{"BILLING_TEST_PAYMENTS", "false"}, {"APP_ENV", "production"}, {"BASE_URL", "0.0.0.0:8080"}} {
		old := os.Getenv(mode.name)
		t.Setenv(mode.name, mode.value)
		cmd("test/finish-trial", "", 404)
		access := call(admin, company, "GET", "access", "", "", 200)
		if access["status"] != "TRIAL" {
			t.Fatal(access)
		}
		t.Setenv(mode.name, old)
	}
	employee := uuid.New()
	exec("INSERT INTO users(id,company_id,email,first_name,password_hash,role,created_at,updated_at) VALUES($1,$2,$3,'Employee','x','EMPLOYEE',now(),now())", employee, company, employee.String()+"@test.invalid")
	call(employee, company, "POST", "test/finish-trial", "", uuid.NewString(), 403)
	cmd("test/finish-trial", "{}", 400)
	key := uuid.NewString()
	ended := call(admin, company, "POST", "test/finish-trial", "", key, 200)
	if ended["access"].(map[string]any)["status"] != "EXPIRED" || ended["test_payments"] != true {
		t.Fatal(ended)
	}
	call(admin, company, "POST", "test/finish-trial", "", key, 200)
	t.Setenv("BILLING_TEST_PAYMENTS", "false")
	call(admin, company, "POST", "test/finish-trial", "", key, 404)
	t.Setenv("BILLING_TEST_PAYMENTS", "true")
	cmd("test/finish-trial", "", 409)
	var team uuid.UUID
	if err := pool.QueryRow(ctx, "SELECT id FROM billing_plans WHERE code='TEAM'").Scan(&team); err != nil {
		t.Fatal(err)
	}
	quote := cmd("quotes", fmt.Sprintf(`{"kind":"RENEW","target":{"plan_id":%q,"cycle":"MONTHLY","packages":{"extra_users":1,"client_packs":1,"extra_pipelines":1},"deactivate_user_ids":[]}}`, team), 201)
	bought := cmd("orders", fmt.Sprintf(`{"quote_id":%q}`, quote["id"]), 200)
	if bought["state"] != "APPLIED" {
		t.Fatal(bought)
	}
	subscription := call(admin, company, "GET", "subscription", "", "", 200)
	if subscription["access"].(map[string]any)["status"] != "ACTIVE" {
		t.Fatal(subscription)
	}
	// A previously paid test period can be activated, without registering another payment.
	prepaidCompany, prepaidAdmin := setup()
	call(prepaidAdmin, prepaidCompany, "POST", "trial", "", uuid.NewString(), 200)
	prepaidQuote := call(prepaidAdmin, prepaidCompany, "POST", "quotes", fmt.Sprintf(`{"kind":"PURCHASE","target":{"plan_id":%q,"cycle":"MONTHLY","packages":{"extra_users":0,"client_packs":0,"extra_pipelines":0},"deactivate_user_ids":[]}}`, team), uuid.NewString(), 201)
	call(prepaidAdmin, prepaidCompany, "POST", "orders", fmt.Sprintf(`{"quote_id":%q}`, prepaidQuote["id"]), uuid.NewString(), 200)
	exec("UPDATE billing_payments SET provider='other' WHERE company_id=$1", prepaidCompany)
	denied := call(prepaidAdmin, prepaidCompany, "POST", "test/finish-trial", "", uuid.NewString(), 409)
	if denied["code"] != "TEST_PAYMENT_REQUIRED" {
		t.Fatal(denied)
	}
	exec("UPDATE billing_payments SET provider='test' WHERE company_id=$1", prepaidCompany)
	activated := call(prepaidAdmin, prepaidCompany, "POST", "test/finish-trial", "", uuid.NewString(), 200)
	if activated["access"].(map[string]any)["status"] != "ACTIVE" {
		t.Fatal(activated)
	}
	var payments int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM billing_payments WHERE company_id=$1", prepaidCompany).Scan(&payments); err != nil || payments != 1 {
		t.Fatalf("payments %d %v", payments, err)
	}
}
