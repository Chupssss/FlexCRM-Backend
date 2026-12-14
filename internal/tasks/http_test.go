package tasks_test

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

	"FlexCRM-Backend/internal/clients"
	"FlexCRM-Backend/internal/routers"
	"FlexCRM-Backend/internal/token"
	"FlexCRM-Backend/internal/users"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTaskAndAccountEndpoints(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL for PostgreSQL integration test")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "task_" + strings.ReplaceAll(uuid.NewString(), "-", "")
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
	company, admin, employee := uuid.New(), uuid.New(), uuid.New()
	exec("INSERT INTO companies(id,name,created_at,updated_at) VALUES($1,'CRM',now(),now())", company)
	exec(`INSERT INTO users(id,company_id,email,password_hash,first_name,role,created_at,updated_at)
 VALUES($1,$3,'admin@example.org','x','A','ADMIN',now(),now()),($2,$3,'staff@example.org','x','B','EMPLOYEE',now(),now())`, admin, employee, company)
	exec("INSERT INTO billing_subscriptions(company_id) VALUES($1)", company)
	exec("INSERT INTO billing_periods(company_id,plan_id,cycle,cycle_start,starts_at,ends_at) SELECT $1,id,'TRIAL',now(),now(),now()+interval '336 hours' FROM billing_plans WHERE code='TEAM'", company)
	otherCompany, otherUser := uuid.New(), uuid.New()
	exec("INSERT INTO companies(id,name,created_at,updated_at) VALUES($1,'Other',now(),now())", otherCompany)
	exec("INSERT INTO users(id,company_id,email,password_hash,first_name,role,created_at,updated_at) VALUES($1,$2,'other@tasks.test','x','Other','EMPLOYEE',now(),now())", otherUser, otherCompany)
	extra := uuid.New()
	exec("INSERT INTO users(id,company_id,email,password_hash,first_name,role,created_at,updated_at) VALUES($1,$2,'extra@tasks.test','x','Extra','EMPLOYEE',now(),now())", extra, company)
	manager := uuid.New()
	exec("INSERT INTO users(id,company_id,email,password_hash,first_name,role,created_at,updated_at) VALUES($1,$2,'manager@tasks.test','x','Manager','MANAGER',now(),now())", manager, company)
	tm := token.NewTokenManager(uuid.NewString())
	mux := http.NewServeMux()
	routers.SetupRouter(mux, routers.Dependencies{Pool: pool, Tokenmanager: tm, UsersHandler: users.NewHandler(users.NewService(users.NewRepository(pool))), ClientsHandler: clients.NewHandler(clients.NewService(clients.NewRepository(pool)))})
	call := func(id uuid.UUID, method, path, body string, want int) map[string]any {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if id != uuid.Nil {
			jwt, e := tm.CreateToken(id, company, "ADMIN", time.Now().Add(time.Hour))
			if e != nil {
				t.Fatal(e)
			}
			r.AddCookie(&http.Cookie{Name: "access-token", Value: jwt})
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d %s, want %d", method, path, w.Code, w.Body, want)
		}
		var result map[string]any
		if w.Code != 204 && strings.HasPrefix(w.Body.String(), "{") {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	call(uuid.Nil, "GET", "/api/tasks/", "", 401)
	call(employee, "POST", "/api/tasks/", `{"title":"X"}`, 403)
	call(admin, "POST", "/api/tasks/", `{"title":" "}`, 400)
	call(admin, "POST", "/api/tasks/", fmt.Sprintf(`{"title":"X","assignee_id":%q}`, otherUser), 400)
	created := call(admin, "POST", "/api/tasks/", fmt.Sprintf(`{"title":"Test","priority":"HIGH","assignee_id":%q,"due_at":"2026-12-20T10:00:00Z"}`, employee), 201)
	path := "/api/tasks/" + created["id"].(string)
	call(employee, "GET", path, "", 200)
	call(extra, "GET", path, "", 404)
	call(extra, "PATCH", path, `{"status":"DONE"}`, 404)
	call(employee, "PATCH", path, `{"title":"Forbidden"}`, 403)
	call(employee, "PATCH", path, `{"status":"DONE","assignee_id":null}`, 403)
	done := call(employee, "PATCH", path, `{"status":"DONE"}`, 200)
	if done["completed_at"] == nil {
		t.Fatal(done)
	}
	reopened := call(employee, "PATCH", path, `{"status":"NEW"}`, 200)
	if reopened["completed_at"] != nil {
		t.Fatal(reopened)
	}
	call(employee, "DELETE", path, "", 403)
	call(admin, "PATCH", path, `{}`, 400)
	call(admin, "PATCH", path, `{"priority":"BAD"}`, 400)
	call(admin, "PATCH", path, `{"role":"ADMIN"}`, 400)
	exec("UPDATE users SET is_active=false WHERE id=$1", extra)
	call(manager, "PATCH", path, fmt.Sprintf(`{"assignee_id":%q}`, extra), 400)
	call(manager, "PATCH", path, fmt.Sprintf(`{"assignee_id":%q}`, otherUser), 400)
	call(manager, "PATCH", path, fmt.Sprintf(`{"assignee_id":%q,"title":"Updated"}`, admin), 200)
	call(employee, "GET", path, "", 404)
	call(manager, "DELETE", path, "", 204)
	call(admin, "GET", path, "", 404)
	// Current-account mutations cannot target another account or grant privileges.
	call(employee, "GET", "/api/me/", "", 200)
	call(employee, "PATCH", "/api/me/", `{"role":"ADMIN"}`, 400)
	call(employee, "PATCH", "/api/me/", `{"email":"not-an-email"}`, 400)
	call(employee, "PATCH", "/api/me/", `{"email":"manager@tasks.test"}`, 409)
	me := call(employee, "PATCH", "/api/me/", `{"first_name":"Changed","email":"changed@tasks.test"}`, 200)
	if me["ID"] != employee.String() || me["Email"] != "changed@tasks.test" || me["Role"] != "EMPLOYEE" {
		t.Fatal(me)
	}
	call(extra, "GET", "/api/me/", "", 401)
	customer := call(admin, "POST", "/api/clients/", `{"client_type":"PERSON","first_name":"First","last_name":"Last","position":"CTO","source":"Referral"}`, 201)
	if customer["position"] != "CTO" || customer["source"] != "Referral" {
		t.Fatal(customer)
	}
	clientPath := "/api/clients/" + customer["id"].(string)
	updated := call(admin, "PUT", clientPath, `{"client_type":"PERSON","first_name":"First","last_name":"Last","position":"CEO","source":"Website"}`, 200)
	if updated["position"] != "CEO" || updated["source"] != "Website" {
		t.Fatal(updated)
	}
	got := call(admin, "GET", clientPath, "", 200)
	if got["source"] != "Website" {
		t.Fatal(got)
	}
	call(admin, "PUT", clientPath, `{"client_type":"PERSON","first_name":"First","last_name":"Last","position":"\u0000"}`, 400)
	exec("UPDATE billing_periods SET starts_at=now()-interval '336 hours',cycle_start=now()-interval '336 hours',ends_at=now() WHERE company_id=$1", company)
	call(admin, "GET", "/api/tasks/", "", 403)
	call(admin, "PATCH", "/api/me/", `{"email":"renew@tasks.test"}`, 200)
}
