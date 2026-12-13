package billing

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A failure saving the idempotency response must roll back the payment and period.
// Concurrent retries must subsequently return one committed payment and response.
func TestCommandTransactionRollbackAndConcurrentReplay(t *testing.T) {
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
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}
	t.Setenv("APP_ENV", "local")
	t.Setenv("BASE_URL", "127.0.0.1:8080")
	t.Setenv("BILLING_TEST_PAYMENTS", "true")
	service := NewService(NewRepository(pool))
	company := uuid.New()
	exec("INSERT INTO companies(id,name,created_at,updated_at) VALUES($1,'Atomic billing',now(),now())", company)
	exec("INSERT INTO billing_subscriptions(company_id) VALUES($1)", company)
	var plan uuid.UUID
	if err := pool.QueryRow(ctx, "SELECT id FROM billing_plans WHERE code='TEAM'").Scan(&plan); err != nil {
		t.Fatal(err)
	}
	makeCommand := func(resource, body string) command {
		return command{Resource: resource, Operation: "POST /api/v1/billing/" + resource, Key: uuid.New(), Body: []byte(body)}
	}
	quoteBody := fmt.Sprintf(`{"kind":"PURCHASE","target":{"plan_id":%q,"cycle":"MONTHLY","packages":{"extra_users":0,"client_packs":0,"extra_pipelines":0}}}`, plan)
	code, data, err := service.mutate(ctx, company, makeCommand("quotes", quoteBody))
	if err != nil || code != 201 {
		t.Fatalf("quote: %d %s %v", code, data, err)
	}
	var quote calculatedQuote
	if err := json.Unmarshal(data, &quote); err != nil {
		t.Fatal(err)
	}
	cmd := makeCommand("orders", fmt.Sprintf(`{"quote_id":%q}`, quote.ID))
	exec(fmt.Sprintf("ALTER TABLE billing_requests ADD CONSTRAINT reject_test_request CHECK(request_key <> '%s'::uuid)", cmd.Key))
	if _, _, err := service.mutate(ctx, company, cmd); err == nil {
		t.Fatal("expected failure saving the idempotency response")
	}
	var rolledBack bool
	err = pool.QueryRow(ctx, `SELECT
	 NOT EXISTS(SELECT 1 FROM billing_payments WHERE company_id=$1)
	 AND NOT EXISTS(SELECT 1 FROM billing_periods WHERE company_id=$1)
	 AND NOT EXISTS(SELECT 1 FROM billing_requests WHERE company_id=$1 AND request_key=$2)
	 AND (SELECT state='QUOTED' FROM billing_orders WHERE company_id=$1 AND id=$3)
	 AND (SELECT revision=0 AND renewal_method_ref IS NULL FROM billing_subscriptions WHERE company_id=$1)`, company, cmd.Key, quote.ID).Scan(&rolledBack)
	if err != nil || !rolledBack {
		t.Fatalf("partial state after rollback: %v", err)
	}
	exec("ALTER TABLE billing_requests DROP CONSTRAINT reject_test_request")
	type result struct {
		code int
		body []byte
		err  error
	}
	const requests = 6
	results := make(chan result, requests)
	for range requests {
		go func() {
			code, body, err := service.mutate(ctx, company, cmd)
			results <- result{code, body, err}
		}()
	}
	var response any
	for range requests {
		got := <-results
		if got.err != nil || got.code != 200 {
			t.Errorf("concurrent replay: %d %s %v", got.code, got.body, got.err)
			continue
		}
		var decoded any
		if err := json.Unmarshal(got.body, &decoded); err != nil {
			t.Error(err)
			continue
		}
		if response == nil {
			response = decoded
		} else if !reflect.DeepEqual(response, decoded) {
			t.Errorf("different results for the same key: %#v vs %#v", response, decoded)
		}
	}
	var exactlyOnce bool
	err = pool.QueryRow(ctx, `SELECT
	 (SELECT count(*)=1 FROM billing_payments WHERE company_id=$1)
	 AND (SELECT count(*)=1 FROM billing_periods WHERE company_id=$1)
	 AND (SELECT count(*)=1 FROM billing_requests WHERE company_id=$1 AND request_key=$2)
	 AND (SELECT revision=1 FROM billing_subscriptions WHERE company_id=$1)`, company, cmd.Key).Scan(&exactlyOnce)
	if err != nil || !exactlyOnce {
		t.Fatalf("duplicate side effects: %v", err)
	}
	cmd.Body = []byte("{}")
	_, _, err = service.mutate(ctx, company, cmd)
	if problem, ok := err.(*apiError); !ok || problem.Code != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("expected idempotency conflict, got %v", err)
	}
	// Foreign-company IDs must remain inaccessible after extracting repository reads.
	other := uuid.New()
	if _, err := service.order(ctx, other, quote.ID); err == nil {
		t.Fatal("foreign order is visible")
	} else if problem, ok := err.(*apiError); !ok || problem.Status != 404 {
		t.Fatalf("foreign order: %v", err)
	}
	payments, err := service.payments(ctx, company, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	page := payments.(paymentPage)
	if len(page.Items) != 1 || page.Next != "" {
		t.Fatalf("payment page: %#v", page)
	}
}
