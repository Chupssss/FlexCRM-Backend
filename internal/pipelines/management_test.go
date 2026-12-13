package pipelines_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"FlexCRM-Backend/internal/pipelines"
	"FlexCRM-Backend/internal/routers"
	"FlexCRM-Backend/internal/token"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPipelineManagement(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL for PostgreSQL integration test")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "pipeline_" + strings.ReplaceAll(uuid.NewString(), "-", "")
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
	exec("UPDATE billing_plans SET pipelines_limit=1 WHERE code='TEAM'")
	tm := token.NewTokenManager(uuid.NewString())
	mux := http.NewServeMux()
	routers.SetupRouter(mux, routers.Dependencies{Pool: pool, Tokenmanager: tm, PipelinesHandler: pipelines.NewHandler(pipelines.NewService(pipelines.NewRepository(pool)))})
	call := func(user uuid.UUID, method, path, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if user != uuid.Nil {
			// У сотрудника устаревшая роль ADMIN в JWT. Действует роль из базы.
			jwt, err := tm.CreateToken(user, company, "ADMIN", time.Now().Add(time.Hour))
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
		return w.Body.String()
	}
	idOf := func(body string) string {
		t.Helper()
		var result struct{ ID uuid.UUID }
		if err := json.Unmarshal([]byte(body), &result); err != nil || result.ID == uuid.Nil {
			t.Fatal(body)
		}
		return result.ID.String()
	}
	const base = "/api/pipelines/"
	const payload = `{"name":" Sales ","description":"B2B"}`
	call(admin, "POST", base, payload, 403)
	exec("INSERT INTO billing_periods(company_id,plan_id,cycle,cycle_start,starts_at,ends_at) SELECT $1,id,'TRIAL',now(),now(),now()+interval '336 hours' FROM billing_plans WHERE code='TEAM'", company)
	for _, route := range []struct{ method, path string }{
		{"POST", ""}, {"PATCH", "p"}, {"DELETE", "p"}, {"POST", "p/stages"}, {"PATCH", "p/stages/s"}, {"DELETE", "p/stages/s"},
	} {
		for _, prefix := range []string{base, "/api/v1/pipelines/"} {
			path := strings.TrimSuffix(prefix+route.path, "/")
			call(uuid.Nil, route.method, path, payload, 401)
			call(employee, route.method, path+"/", payload, 403)
		}
	}
	for _, bad := range []string{`{}`, `{"name":" "}`, `{"name":"X","company_id":1}`, `{"name":"X"}{}`, `{"name":"X","description":"\u0000"}`} {
		call(admin, "POST", base, bad, 400)
	}
	pid := idOf(call(admin, "POST", base, payload, 201))
	path := base + pid
	if got := call(admin, "POST", base, payload, 409); !strings.Contains(got, "PIPELINE_LIMIT_EXCEEDED") {
		t.Fatal(got)
	}
	call(admin, "PATCH", path, `{}`, 400)
	if got := call(admin, "PATCH", path, `{"name":"New"}`, 200); !strings.Contains(got, `"description":"B2B"`) || !strings.Contains(got, `"name":"New"`) {
		t.Fatal(got)
	}
	if got := call(admin, "PATCH", path, `{"description":""}`, 200); !strings.Contains(got, `"description":null`) {
		t.Fatal(got)
	}
	stages := path + "/stages"
	a := idOf(call(admin, "POST", stages, `{"name":"A"}`, 201))
	b := idOf(call(admin, "POST", stages+"/", `{"name":"B","position":0}`, 201))
	checkOrder := func(names ...string) {
		t.Helper()
		var list []pipelines.Stage
		body := call(employee, "GET", stages, "", 200)
		if err := json.Unmarshal([]byte(body), &list); err != nil || len(list) != len(names) {
			t.Fatal(body)
		}
		for i, name := range names {
			if list[i].Name != name || list[i].Position != i {
				t.Fatal(body)
			}
		}
	}
	checkOrder("B", "A")
	if got := call(admin, "PATCH", "/api/v1/pipelines/"+pid+"/stages/"+a+"/", `{"position":0,"name":"Won","stage_type":"WON"}`, 200); !strings.Contains(got, `"stage_type":"WON"`) {
		t.Fatal(got)
	}
	checkOrder("Won", "B")
	for _, bad := range []string{`{}`, `{"position":2}`, `{"position":-1}`, `{"stage_type":"UNKNOWN"}`} {
		call(admin, "PATCH", stages+"/"+a, bad, 400)
	}
	call(admin, "DELETE", stages+"/"+uuid.NewString(), "", 404)
	call(admin, "DELETE", stages+"/"+a, "", 204)
	checkOrder("B")
	other, foreign := uuid.New(), uuid.New()
	exec("INSERT INTO companies(id,name,created_at,updated_at) VALUES($1,'Other',now(),now())", other)
	exec("INSERT INTO pipelines(id,company_id,name,created_at,updated_at) VALUES($1,$2,'Other',now(),now())", foreign, other)
	foreignPath := base + foreign.String()
	call(admin, "PATCH", foreignPath, payload, 404)
	call(admin, "DELETE", foreignPath, "", 404)
	call(admin, "POST", foreignPath+"/stages", `{"name":"X"}`, 404)
	call(admin, "PATCH", foreignPath+"/stages/"+b, `{"name":"X"}`, 404)
	call(admin, "DELETE", foreignPath+"/stages/"+b, "", 404)
	exec(`INSERT INTO clients(id,company_id,created_by,client_type,company_name,created_at,updated_at) VALUES($1,$2,$3,'COMPANY','CRM',now(),now())`, client, company, admin)
	exec(`INSERT INTO deals(company_id,client_id,pipeline_id,stage_id,created_by,title,created_at,updated_at) VALUES($1,$2,$3,$4,$5,'Deal',now(),now())`, company, client, pid, b, admin)
	call(admin, "DELETE", stages+"/"+b, "", 409)
	call(admin, "DELETE", path, "", 409)
	checkOrder("B")
	exec("DELETE FROM deals WHERE company_id=$1", company)
	call(admin, "DELETE", path+"/", "", 204)
	call(admin, "GET", stages, "", 404)
	call(admin, "POST", base, payload, 201)
}
