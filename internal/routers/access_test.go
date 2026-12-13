package routers_test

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

	"FlexCRM-Backend/internal/auth"
	"FlexCRM-Backend/internal/clients"
	"FlexCRM-Backend/internal/deals"
	"FlexCRM-Backend/internal/general"
	"FlexCRM-Backend/internal/pipelines"
	"FlexCRM-Backend/internal/routers"
	"FlexCRM-Backend/internal/token"
	"FlexCRM-Backend/internal/users"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func accessDB(t *testing.T, apply24 bool) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL for PostgreSQL integration test")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "access_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		pool.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer pool.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	files, err := filepath.Glob("../../migrations/*.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if !apply24 && strings.Contains(file, "000024_") {
			continue
		}
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = pool.Exec(ctx, string(b)); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	return pool
}

type accessActor struct {
	id, company uuid.UUID
	role        string
}
type accessFixture struct {
	pool                                                      *pgxpool.Pool
	mux                                                       *http.ServeMux
	tm                                                        *token.TokenManager
	actors                                                    map[string]accessActor
	foreignClient, foreignPipeline, foreignStage, foreignDeal uuid.UUID
}

func newAccessFixture(t *testing.T) *accessFixture {
	t.Helper()
	f := &accessFixture{pool: accessDB(t, true), tm: token.NewTokenManager(uuid.NewString()), mux: http.NewServeMux(), actors: map[string]accessActor{}}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := f.pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, tenant := range []string{"own", "other"} {
		company := uuid.New()
		exec("INSERT INTO companies(id,name,created_at,updated_at) VALUES($1,$2,now(),now())", company, tenant)
		for _, role := range []string{"ADMIN", "MANAGER", "EMPLOYEE"} {
			id := uuid.New()
			f.actors[tenant+role] = accessActor{id, company, role}
			exec("INSERT INTO users(id,company_id,email,password_hash,first_name,role,created_at,updated_at) VALUES($1,$2,$3,'x',$4,$4,now(),now())", id, company, id.String()+"@access.test", role)
		}
		exec("INSERT INTO billing_subscriptions(company_id) VALUES($1)", company)
		exec("INSERT INTO billing_periods(company_id,plan_id,cycle,cycle_start,starts_at,ends_at) SELECT $1,id,'TRIAL',now(),now(),now()+interval '336 hours' FROM billing_plans WHERE code='TEAM'", company)
	}
	other := f.actors["otherADMIN"]
	f.foreignClient, f.foreignPipeline, f.foreignStage, f.foreignDeal = uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec("INSERT INTO clients(id,company_id,created_by,client_type,first_name,last_name,created_at,updated_at) VALUES($1,$2,$3,'PERSON','Foreign','Client',now(),now())", f.foreignClient, other.company, other.id)
	exec("INSERT INTO pipelines(id,company_id,name,created_at,updated_at) VALUES($1,$2,'Foreign',now(),now())", f.foreignPipeline, other.company)
	exec("INSERT INTO pipeline_stages(id,pipeline_id,name,position,stage_type,created_at,updated_at) VALUES($1,$2,'New',0,'OPEN',now(),now())", f.foreignStage, f.foreignPipeline)
	exec("INSERT INTO deals(id,company_id,created_by,client_id,pipeline_id,stage_id,title,created_at,updated_at) VALUES($1,$2,$3,$4,$5,$6,'Foreign',now(),now())", f.foreignDeal, other.company, other.id, f.foreignClient, f.foreignPipeline, f.foreignStage)
	routers.SetupRouter(f.mux, routers.Dependencies{Pool: f.pool, Tokenmanager: f.tm, AuthHandler: auth.NewHandler(auth.NewService(auth.SaveRepoConn(f.pool), f.tm)), GeneralHandler: general.NewHandler(general.NewService(general.NewRepository(f.pool))), ClientsHandler: clients.NewHandler(clients.NewService(clients.NewRepository(f.pool))), DealsHandler: deals.NewHandler(deals.NewService(deals.NewRepository(f.pool))), PipelinesHandler: pipelines.NewHandler(pipelines.NewService(pipelines.NewRepository(f.pool))), UsersHandler: users.NewHandler(users.NewService(users.NewRepository(f.pool)))})
	return f
}
func (f *accessFixture) call(t *testing.T, a accessActor, method, path, body string, want int) []byte {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if a.id != uuid.Nil {
		jwt, err := f.tm.CreateToken(a.id, a.company, a.role, time.Now().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: "access-token", Value: jwt})
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s %s [%s]: got %d %s want %d", method, path, a.role, w.Code, w.Body, want)
	}
	return w.Body.Bytes()
}
func TestCRMRoleMatrixAndAliases(t *testing.T) {
	f := newAccessFixture(t)
	employee := f.actors["ownEMPLOYEE"]
	manager := f.actors["ownMANAGER"]
	admin := f.actors["ownADMIN"]
	id := uuid.NewString()
	routes := []struct{ method, path string }{{"GET", "/api/general"}, {"POST", "/api/register/user"}, {"GET", "/api/deals"}, {"POST", "/api/deals"}, {"PATCH", "/api/deals/" + id}, {"PATCH", "/api/deals/" + id + "/stage"}, {"DELETE", "/api/deals/" + id}}
	for _, r := range []struct{ method, suffix string }{{"GET", ""}, {"POST", ""}, {"GET", "/" + id}, {"PUT", "/" + id}, {"DELETE", "/" + id}, {"GET", "/" + id + "/contacts"}, {"POST", "/" + id + "/contacts"}, {"PUT", "/" + id + "/contacts/" + id}, {"DELETE", "/" + id + "/contacts/" + id}, {"GET", "/" + id + "/comments"}, {"POST", "/" + id + "/comments"}, {"PUT", "/" + id + "/comments/" + id}, {"DELETE", "/" + id + "/comments/" + id}, {"GET", "/" + id + "/tags"}, {"PUT", "/" + id + "/tags"}} {
		routes = append(routes, struct{ method, path string }{r.method, "/api/clients" + r.suffix})
	}
	for _, prefix := range []string{"/api", "/api/v1"} {
		for _, r := range []struct{ method, suffix string }{{"GET", "/users"}, {"POST", "/users"}, {"GET", "/users/" + id}, {"PATCH", "/users/" + id}, {"GET", "/users/options"}, {"GET", "/tags"}, {"POST", "/tags"}, {"GET", "/pipelines/" + id + "/stages"}, {"POST", "/pipelines"}, {"PATCH", "/pipelines/" + id}, {"DELETE", "/pipelines/" + id}, {"POST", "/pipelines/" + id + "/stages"}, {"PATCH", "/pipelines/" + id + "/stages/" + id}, {"DELETE", "/pipelines/" + id + "/stages/" + id}} {
			routes = append(routes, struct{ method, path string }{r.method, prefix + r.suffix})
		}
	}
	routes = append(routes, struct{ method, path string }{"GET", "/api/pipelines"}, struct{ method, path string }{"GET", "/api/v1/pipelines/options"})
	for _, route := range routes {
		for _, suffix := range []string{"", "/"} {
			path := route.path + suffix
			t.Run(route.method+path, func(t *testing.T) { f.call(t, employee, route.method, path, `{}`, 403) })
		}
	}
	// Stale ADMIN claims must not bypass the database role or active flag.
	stale := employee
	stale.role = "ADMIN"
	f.call(t, stale, "GET", "/api/clients/", "", 403)
	stale = manager
	stale.role = "EMPLOYEE"
	f.call(t, stale, "GET", "/api/clients/", "", 200)
	for _, a := range []accessActor{admin, manager} {
		for _, path := range []string{"/api/general/", "/api/clients/", "/api/deals/", "/api/pipelines/", "/api/users/"} {
			f.call(t, a, "GET", path, "", 200)
		}
	}
	for _, path := range []string{"/api/users/", "/api/v1/users/", "/api/register/user/", "/api/pipelines/"} {
		f.call(t, manager, "POST", path, `{}`, 403)
	}
	if _, err := f.pool.Exec(t.Context(), "UPDATE users SET is_active=false WHERE id=$1", employee.id); err != nil {
		t.Fatal(err)
	}
	f.call(t, staleActor(employee, "ADMIN"), "GET", "/api/clients/", "", 401)
}
func staleActor(a accessActor, role string) accessActor { a.role = role; return a }

func TestCRMCompanyBoundaries(t *testing.T) {
	f := newAccessFixture(t)
	for _, name := range []string{"ownADMIN", "ownMANAGER"} {
		a := f.actors[name]
		for _, path := range []string{"/api/clients/", "/api/deals/", "/api/pipelines/", "/api/users/"} {
			data := f.call(t, a, "GET", path, "", 200)
			if strings.Contains(string(data), f.foreignClient.String()) || strings.Contains(string(data), f.foreignPipeline.String()) || strings.Contains(string(data), f.foreignDeal.String()) || strings.Contains(string(data), f.actors["otherADMIN"].id.String()) {
				t.Fatalf("foreign record leaked: %s", data)
			}
		}
		f.call(t, a, "GET", "/api/clients/"+f.foreignClient.String()+"/", "", 404)
		f.call(t, a, "PUT", "/api/clients/"+f.foreignClient.String()+"/", `{"client_type":"PERSON","first_name":"Changed","last_name":"Foreign"}`, 404)
		f.call(t, a, "DELETE", "/api/clients/"+f.foreignClient.String()+"/", "", 404)
		f.call(t, a, "GET", "/api/users/"+f.actors["otherADMIN"].id.String()+"/", "", 404)
		f.call(t, a, "GET", "/api/pipelines/"+f.foreignPipeline.String()+"/stages/", "", 404)
		f.call(t, a, "PATCH", "/api/deals/"+f.foreignDeal.String()+"/", `{"title":"Changed"}`, 404)
		f.call(t, a, "DELETE", "/api/deals/"+f.foreignDeal.String()+"/", "", 404)
		f.call(t, a, "PATCH", "/api/deals/"+f.foreignDeal.String()+"/stage/", fmt.Sprintf(`{"stage_id":%q}`, f.foreignStage), 404)
	}
	admin := f.actors["ownADMIN"]
	f.call(t, admin, "PATCH", "/api/users/"+f.actors["otherEMPLOYEE"].id.String()+"/", `{"isActive":false}`, 404)
	for _, prefix := range []string{"/api/pipelines/", "/api/v1/pipelines/"} {
		f.call(t, admin, "PATCH", prefix+f.foreignPipeline.String()+"/", `{"name":"Changed"}`, 404)
		f.call(t, admin, "DELETE", prefix+f.foreignPipeline.String()+"/", "", 404)
		f.call(t, admin, "DELETE", prefix+f.foreignPipeline.String()+"/stages/"+f.foreignStage.String()+"/", "", 404)
	}
}

func TestTasksTenantIsolationAndProfileWithoutSubscription(t *testing.T) {
	f := newAccessFixture(t)
	admin, manager, employee, other := f.actors["ownADMIN"], f.actors["ownMANAGER"], f.actors["ownEMPLOYEE"], f.actors["otherADMIN"]
	created := f.call(t, manager, "POST", "/api/tasks/", fmt.Sprintf(`{"title":"Own task","assignee_id":%q}`, employee.id), 201)
	var task struct {
		ID uuid.UUID `json:"id"`
	}
	if err := json.Unmarshal(created, &task); err != nil {
		t.Fatal(err)
	}
	path := "/api/tasks/" + task.ID.String() + "/"
	f.call(t, other, "GET", path, "", 404)
	f.call(t, other, "PATCH", path, `{"status":"DONE"}`, 404)
	f.call(t, other, "DELETE", path, "", 404)
	data := f.call(t, other, "GET", "/api/tasks/", "", 200)
	if strings.Contains(string(data), task.ID.String()) {
		t.Fatal("foreign task leaked")
	}
	own := f.call(t, employee, "GET", path, "", 200)
	var scope struct {
		CompanyID uuid.UUID `json:"company_id"`
		CreatedBy uuid.UUID `json:"created_by"`
	}
	if err := json.Unmarshal(own, &scope); err != nil {
		t.Fatal(err)
	}
	if scope.CompanyID != manager.company || scope.CreatedBy != manager.id {
		t.Fatalf("wrong task ownership: %s", own)
	}
	f.call(t, employee, "PATCH", path, `{"status":"IN_PROGRESS"}`, 200)
	unassigned := f.call(t, admin, "POST", "/api/tasks/", `{"title":"Unassigned"}`, 201)
	var hidden struct {
		ID uuid.UUID `json:"id"`
	}
	if err := json.Unmarshal(unassigned, &hidden); err != nil {
		t.Fatal(err)
	}
	data = f.call(t, employee, "GET", "/api/tasks/", "", 200)
	if !strings.Contains(string(data), task.ID.String()) || strings.Contains(string(data), hidden.ID.String()) {
		t.Fatal("incorrect employee task scope")
	}
	f.call(t, manager, "POST", "/api/tasks/", fmt.Sprintf(`{"title":"Foreign assignee","assignee_id":%q}`, other.id), 400)
	f.call(t, manager, "PATCH", path, fmt.Sprintf(`{"assignee_id":%q}`, other.id), 400)
	f.call(t, manager, "POST", "/api/tasks/", fmt.Sprintf(`{"title":"Foreign client","client_id":%q}`, f.foreignClient), 400)
	f.call(t, manager, "POST", "/api/tasks/", fmt.Sprintf(`{"title":"Foreign deal","deal_id":%q}`, f.foreignDeal), 400)
	if _, err := f.pool.Exec(t.Context(), "UPDATE users SET is_active=false WHERE id=$1", manager.id); err != nil {
		t.Fatal(err)
	}
	f.call(t, admin, "POST", "/api/tasks/", fmt.Sprintf(`{"title":"Inactive assignee","assignee_id":%q}`, manager.id), 400)
	f.call(t, admin, "PATCH", path, fmt.Sprintf(`{"assignee_id":%q}`, manager.id), 400)
	// No billing row at all must not block current-account reads/updates.
	if _, err := f.pool.Exec(t.Context(), "DELETE FROM billing_periods WHERE company_id=$1", admin.company); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), "DELETE FROM billing_subscriptions WHERE company_id=$1", admin.company); err != nil {
		t.Fatal(err)
	}
	f.call(t, employee, "GET", "/api/me/", "", 200)
	f.call(t, employee, "PATCH", "/api/me/", `{"first_name":"Updated","last_name":"Name","email":"updated@access.test"}`, 200)
	f.call(t, employee, "PATCH", "/api/me/", fmt.Sprintf(`{"email":%q}`, other.id.String()+"@access.test"), 409)
	for _, body := range []string{`{"role":"ADMIN"}`, `{"is_active":true}`, fmt.Sprintf(`{"id":%q,"email":"hijack@access.test"}`, other.id)} {
		f.call(t, employee, "PATCH", "/api/me/", body, 400)
	}
	forged := employee
	forged.company = other.company
	f.call(t, forged, "GET", "/api/me/", "", 401)
}

func TestSubscriptionBackfillMigration(t *testing.T) {
	pool := accessDB(t, false)
	ctx := t.Context()
	missing, existing := uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{missing, existing} {
		if _, err := pool.Exec(ctx, "INSERT INTO companies(id,name,created_at,updated_at) VALUES($1,'Legacy',now(),now())", id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, "INSERT INTO billing_subscriptions(company_id,auto_renew,renewal_method_ref,revision) VALUES($1,true,'existing-provider',7)", existing); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO billing_periods(company_id,plan_id,cycle,cycle_start,starts_at,ends_at) SELECT $1,id,'TRIAL',now(),now(),now()+interval '336 hours' FROM billing_plans WHERE code='TEAM'", existing); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"000024_repair_billing_and_task_indexes.up.sql", "000024_repair_billing_and_task_indexes.down.sql", "000024_repair_billing_and_task_indexes.up.sql"} {
		b, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = pool.Exec(ctx, string(b)); err != nil {
			t.Fatal(err)
		}
	}
	var count, revision, periods int
	var auto bool
	var method, status string
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM billing_subscriptions").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT revision,auto_renew,renewal_method_ref FROM billing_subscriptions WHERE company_id=$1", existing).Scan(&revision, &auto, &method); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM billing_periods WHERE company_id=$1", existing).Scan(&periods); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT status FROM billing_access WHERE company_id=$1", missing).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if count != 2 || revision != 7 || !auto || method != "existing-provider" || periods != 1 || status != "NO_SUBSCRIPTION" {
		t.Fatalf("backfill changed existing state: %d %d %t %s %d %s", count, revision, auto, method, periods, status)
	}
}

func TestMeAfterLoginWithoutSubscription(t *testing.T) {
	f := newAccessFixture(t)
	email := uuid.NewString() + "@login.test"
	registerBody := fmt.Sprintf(`{"company_name":"No subscription","first_name":"First","last_name":"Last","email":%q,"password":"Account-test-password!"}`, email)
	register := httptest.NewRecorder()
	f.mux.ServeHTTP(register, httptest.NewRequest("POST", "/api/register/", strings.NewReader(registerBody)))
	if register.Code != 201 {
		t.Fatalf("register %d %s", register.Code, register.Body)
	}
	login := httptest.NewRecorder()
	f.mux.ServeHTTP(login, httptest.NewRequest("POST", "/api/login/", strings.NewReader(fmt.Sprintf(`{"email":%q,"password":"Account-test-password!"}`, email))))
	if login.Code != 200 {
		t.Fatalf("login %d %s", login.Code, login.Body)
	}
	var cookie *http.Cookie
	for _, c := range login.Result().Cookies() {
		if c.Name == "access-token" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("login did not set access-token")
	}
	for _, method := range []string{"GET", "PATCH"} {
		req := httptest.NewRequest(method, "/api/me/", strings.NewReader(`{"first_name":"Changed","last_name":"Updated"}`))
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("%s me after login %d %s", method, w.Code, w.Body)
		}
		var me struct {
			ID, CompanyID                      uuid.UUID
			First_Name, Last_Name, Email, Role string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &me); err != nil {
			t.Fatal(err)
		}
		if me.Email != email || me.Role != "ADMIN" {
			t.Fatalf("wrong account %s", w.Body)
		}
		if method == "PATCH" && (me.First_Name != "Changed" || me.Last_Name != "Updated") {
			t.Fatal("profile changes not saved")
		}
		var status string
		if err := f.pool.QueryRow(t.Context(), "SELECT status FROM billing_access WHERE company_id=$1", me.CompanyID).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status != "NO_SUBSCRIPTION" {
			t.Fatalf("unexpected access %s", status)
		}
	}
}

func TestSubscriptionTestPaymentsFlag(t *testing.T) {
	f := newAccessFixture(t)
	t.Setenv("APP_ENV", "local")
	t.Setenv("BASE_URL", "127.0.0.1:8080")
	for _, mode := range []struct {
		env, enabled string
		want         bool
	}{{"local", "false", false}, {"local", "true", true}, {"production", "true", false}} {
		t.Setenv("APP_ENV", mode.env)
		t.Setenv("BILLING_TEST_PAYMENTS", mode.enabled)
		data := f.call(t, f.actors["ownADMIN"], "GET", "/api/v1/billing/subscription", "", 200)
		var response struct {
			TestPayments *bool `json:"test_payments"`
		}
		if err := json.Unmarshal(data, &response); err != nil {
			t.Fatal(err)
		}
		if response.TestPayments == nil || *response.TestPayments != mode.want {
			t.Fatalf("unexpected test_payments for %+v: %s", mode, data)
		}
	}
}
