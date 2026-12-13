package tasks_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"FlexCRM-Backend/internal/routers"
	"FlexCRM-Backend/internal/tasks"
	"FlexCRM-Backend/internal/token"
	"FlexCRM-Backend/internal/users"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTasksAndAccount(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "tasks_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), query, args...); err != nil {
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
	company, other := uuid.New(), uuid.New()
	admin, worker, foreign := uuid.New(), uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{company, other} {
		exec("INSERT INTO companies(id,name,created_at,updated_at) VALUES($1,'CRM',now(),now())", id)
		exec("INSERT INTO billing_subscriptions(company_id) VALUES($1)", id)
		exec("INSERT INTO billing_periods(company_id,plan_id,cycle,cycle_start,starts_at,ends_at) SELECT $1,id,'TRIAL',now(),now(),now()+interval '14 days' FROM billing_plans WHERE code='TEAM'", id)
	}
	for _, row := range []struct {
		id, company uuid.UUID
		role        string
	}{{admin, company, "ADMIN"}, {worker, company, "EMPLOYEE"}, {foreign, other, "ADMIN"}} {
		exec("INSERT INTO users(id,company_id,email,password_hash,first_name,role,created_at,updated_at) VALUES($1,$2,$3,'hidden','User',$4,now(),now())", row.id, row.company, row.id.String()+"@example.org", row.role)
	}
	manager := token.NewTokenManager(uuid.NewString())
	mux := http.NewServeMux()
	routers.SetupRouter(mux, routers.Dependencies{Pool: pool, Tokenmanager: manager, UsersHandler: users.NewHandler(users.NewService(users.NewRepository(pool)))})
	call := func(user, tenant uuid.UUID, method, path, body string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if user != uuid.Nil {
			jwt, err := manager.CreateToken(user, tenant, "ADMIN", time.Now().Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			r.AddCookie(&http.Cookie{Name: "access-token", Value: jwt})
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d %s, want %d", method, path, w.Code, w.Body, want)
		}
		return w.Body.Bytes()
	}
	call(uuid.Nil, company, "GET", "/api/me/", "", 401)
	if body := call(worker, company, "GET", "/api/me/", "", 200); strings.Contains(string(body), "hidden") || !strings.Contains(string(body), "EMPLOYEE") {
		t.Fatal(string(body))
	}
	call(worker, company, "PATCH", "/api/me/", `{"role":"ADMIN"}`, 400)
	call(worker, company, "PATCH", "/api/me/", `{"first_name":"Changed","email":"changed@example.org"}`, 200)
	call(admin, company, "PATCH", "/api/me/", `{"email":"changed@example.org"}`, 409)
	call(worker, other, "GET", "/api/me/", "", 401)
	call(uuid.Nil, company, "GET", "/api/tasks/", "", 401)
	call(worker, company, "POST", "/api/tasks/", `{"title":"Denied"}`, 403)
	call(admin, company, "POST", "/api/tasks/", `{"title":"Cross tenant","assignee_id":"`+foreign.String()+`"}`, 400)
	var created tasks.Task
	if err := json.Unmarshal(call(admin, company, "POST", "/api/tasks/", `{"title":"Assigned","assignee_id":"`+worker.String()+`"}`, 201), &created); err != nil {
		t.Fatal(err)
	}
	path := "/api/tasks/" + created.ID.String() + "/"
	call(foreign, other, "GET", path, "", 404)
	call(worker, company, "PATCH", path, `{"title":"Forbidden"}`, 403)
	if err := json.Unmarshal(call(worker, company, "PATCH", path, `{"status":"DONE"}`, 200), &created); err != nil || created.CompletedAt == nil {
		t.Fatalf("completion: %+v %v", created, err)
	}
	call(worker, company, "DELETE", path, "", 403)
	call(admin, company, "POST", "/api/tasks/", `{"title":"Unassigned"}`, 201)
	var visible []tasks.Task
	if err := json.Unmarshal(call(worker, company, "GET", "/api/tasks/", "", 200), &visible); err != nil || len(visible) != 1 {
		t.Fatalf("visibility: %+v %v", visible, err)
	}
	call(admin, company, "PATCH", path, `{"assignee_id":null,"due_at":null,"status":"NEW"}`, 200)
	call(worker, company, "GET", path, "", 404)
	call(admin, company, "GET", "/api/tasks/00000000-0000-0000-0000-000000000000/", "", 400)
	call(admin, company, "DELETE", path, "", 204)
	call(admin, company, "GET", path, "", 404)
	exec("UPDATE users SET is_active=false WHERE id=$1", worker)
	call(worker, company, "GET", "/api/me/", "", 401)
}
