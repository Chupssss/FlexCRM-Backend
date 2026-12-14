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
func TestPurchaseAndRenew(t *testing.T) {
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
	c, u := uuid.New(), uuid.New()
	exec("INSERT INTO companies(id,name,created_at,updated_at) VALUES($1,'billing test',now(),now())", c)
	exec("INSERT INTO users(id,company_id,email,first_name,password_hash,role,created_at,updated_at) VALUES($1,$2,$3,'test','test','ADMIN',now(),now())", u, c, u.String()+"@example.test")
	exec("INSERT INTO billing_subscriptions(company_id) VALUES($1)", c)
	tm := token.NewTokenManager("test")
	jwt, err := tm.CreateToken(u, c, "ADMIN", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	NewHandler(NewService(NewRepository(pool))).Register(mux, tm)
	call := func(method, path, body, key string, want int) map[string]any {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/billing/"+path, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: "access-token", Value: jwt})
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d %s, want %d", method, path, w.Code, w.Body, want)
		}
		var result map[string]any
		if method != http.MethodHead {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatalf("%s %s: cannot decode response %q: %v", method, path, w.Body, err)
			}
		}
		return result
	}
	t.Setenv("APP_ENV", "local")
	t.Setenv("BASE_URL", "127.0.0.1:8080")
	t.Setenv("BILLING_TEST_PAYMENTS", "false")
	var plan uuid.UUID
	if err := pool.QueryRow(ctx, "SELECT id FROM billing_plans WHERE code='START'").Scan(&plan); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"kind":"PURCHASE","target":{"plan_id":"%s","cycle":"MONTHLY","packages":{"extra_users":1,"client_packs":0,"extra_pipelines":0}}}`, plan)
	q := call("POST", "quotes", body, uuid.NewString(), 201)
	if q["due_now"] != float64(138000) {
		t.Fatal(q)
	}
	pay := fmt.Sprintf(`{"quote_id":"%s"}`, q["id"])
	call("POST", "orders", pay, uuid.NewString(), 402)
	t.Setenv("BILLING_TEST_PAYMENTS", "true")
	key := uuid.NewString()
	for range 2 {
		if got := call("POST", "orders", pay, key, 200); got["state"] != "APPLIED" {
			t.Fatal(got)
		}
	}
	call("POST", "orders", "{}", key, 409)
	change := strings.Replace(strings.Replace(body, "PURCHASE", "CHANGE", 1), `"extra_users":1`, `"extra_users":0`, 1)
	reduction := call("POST", "quotes", change, uuid.NewString(), 201)
	if got := call("POST", "orders", fmt.Sprintf(`{"quote_id":"%s"}`, reduction["id"]), uuid.NewString(), 200); got["state"] != "SCHEDULED" {
		t.Fatal(got)
	}
	orderPath := fmt.Sprintf("orders/%s", reduction["id"])
	call(http.MethodHead, orderPath, "", uuid.NewString(), http.StatusOK)
	call(http.MethodHead, orderPath, "", "", http.StatusOK)
	if got := call(http.MethodGet, orderPath, "", "", http.StatusOK); got["state"] != "SCHEDULED" {
		t.Fatalf("order state after HEAD: %v", got["state"])
	}
	call("PUT", "auto-renew", `{"auto_renew":true}`, uuid.NewString(), 200)
	exec("UPDATE billing_periods SET starts_at=now()-interval '30 days',cycle_start=now()-interval '30 days',ends_at=now()-interval '1 hour' WHERE company_id=$1", c)
	if err := NewService(NewRepository(pool)).ProcessDue(ctx); err != nil {
		t.Fatal(err)
	}
	if got := call("GET", "access", "", "", 200); got["status"] != "ACTIVE" {
		t.Fatal(got)
	}
	var ok bool
	err = pool.QueryRow(ctx, `SELECT count(*)=2 AND min(ends_at)=max(starts_at) FROM billing_periods WHERE company_id=$1`, c).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("renewal gap or duplicate payment: %v", err)
	}

	if got := call("GET", "subscription", "", "", 200); got["recurring"] != float64(99000) {
		t.Fatal(got)
	}
	t.Setenv("BILLING_RETENTION_ENABLED", "true")
	abandoned := uuid.New()
	exec("INSERT INTO companies(id,name,created_at,updated_at) VALUES($1,'lost',now()-interval '366 days',now())", abandoned)
	exec("INSERT INTO billing_subscriptions(company_id) VALUES($1)", abandoned)
	if err := NewService(NewRepository(pool)).ProcessDue(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*)=1 AND bool_and(id=$1) FROM companies", c).Scan(&ok); err != nil || !ok {
		t.Fatalf("retention: %v", err)
	}

	// Когда доступ к CRM закрыт, администратор всё ещё может выбрать места при оплате.
	exec("INSERT INTO users(company_id,email,first_name,password_hash,role,created_at,updated_at) VALUES($1,'staff@example.test','Staff','test','EMPLOYEE',now(),now())", c)
	exec("UPDATE billing_plans SET users_limit=1 WHERE code='START'")
	exec("UPDATE billing_periods SET starts_at=starts_at-interval '60 days',cycle_start=cycle_start-interval '60 days',ends_at=ends_at-interval '60 days' WHERE company_id=$1", c)
	conflict := call("POST", "quotes", strings.Replace(change, "CHANGE", "RENEW", 1), uuid.NewString(), 409)
	details := conflict["details"].(map[string]any)
	if details["required_deactivations"] != float64(1) || len(details["seat_options"].([]any)) != 1 {
		t.Fatal(conflict)
	}
}
