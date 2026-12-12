package clients_test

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
	"FlexCRM-Backend/internal/token"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestInvalidRequests(t *testing.T) {
	manager := token.NewTokenManager("test-secret")
	cookie, err := manager.CreateToken(uuid.New(), uuid.New(), "ADMIN", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	mux := profileRouter(manager, clients.NewHandler(clients.NewService(nil)), lookupTestAdmin)
	cases := []struct{ method, path, body string }{
		{"POST", "/api/clients/", `{"client_type":"person","first_name":"Иван","last_name":"Петров"}`},
		{"POST", "/api/clients/", `{"client_type":" PERSON ","first_name":"Иван","last_name":"Петров"}`},
		{"POST", "/api/clients/11111111-1111-1111-1111-111111111111/contacts/", `{"first_name":"Иван","is_primary":null}`},
		{"PUT", "/api/clients/11111111-1111-1111-1111-111111111111/contacts/22222222-2222-2222-2222-222222222222/", `{"first_name":"Иван","is_primary":null}`},
		{"POST", "/api/clients/11111111-1111-1111-1111-111111111111/contacts/", `{"first_name":"Иван","unexpected":true}`},
		{"GET", "/api/clients/not-a-uuid/", ""},
		{"GET", "/api/v1/clients?responsible_user_id=bad", ""},
		{"POST", "/api/clients/", `{"client_type":"PERSON","first_name":"Иван"}`},
		{"POST", "/api/clients/", `{"unknown":true}`},
		{"POST", "/api/clients/", `null`},
		{"POST", "/api/clients/", `{} {}`},
		{"POST", "/api/tags/", `{"name":" "}`},
		{"POST", "/api/clients/11111111-1111-1111-1111-111111111111/comments/", `{"text":" "}`},
		{"POST", "/api/clients/11111111-1111-1111-1111-111111111111/contacts/", `{"first_name":"Иван","email":"не email"}`},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		r.AddCookie(&http.Cookie{Name: "access-token", Value: cookie})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s %s: %d %s", c.method, c.path, w.Code, w.Body.String())
		}
		var response map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response["code"] == "" {
			t.Errorf("invalid error response: %s", w.Body.String())
		}
	}
}

func TestClientsDatabase(t *testing.T) {
	dsn := os.Getenv("CLIENTS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set CLIENTS_TEST_DATABASE_URL to run database checks")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "clients_test_" + uuid.NewString()[:8]
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := admin.Exec(cleanup, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	files, err := filepath.Glob("../../migrations/*.up.sql")
	if err != nil || len(files) == 0 {
		t.Fatal("cannot find migrations")
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(ctx, string(data)); err != nil {
			t.Fatal(err)
		}
	}
	company := uuid.New()
	otherCompany := uuid.New()
	user, otherUser, inactive := uuid.New(), uuid.New(), uuid.New()
	for i, id := range []uuid.UUID{company, otherCompany} {
		if _, err = db.Exec(ctx, `INSERT INTO companies VALUES ($1,$2,NULL,NOW(),NOW())`, id, fmt.Sprintf("Company %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	for i, id := range []uuid.UUID{user, otherUser, inactive} {
		companyID := company
		if i == 1 {
			companyID = otherCompany
		}
		if _, err = db.Exec(ctx, `INSERT INTO users (id,company_id,email,password_hash,first_name,last_name,role,is_active,created_at,updated_at) VALUES ($1,$2,$3,'test','Иван','Иванов','ADMIN',$4,NOW(),NOW())`, id, companyID, fmt.Sprintf("user%d@example.test", i), i != 2); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec(ctx, `UPDATE users SET role='EMPLOYEE' WHERE id=$1`, user); err != nil {
		t.Fatal(err)
	}
	adminUser := uuid.New()
	if _, err = db.Exec(ctx, `INSERT INTO users (id,company_id,email,password_hash,first_name,role,is_active,created_at,updated_at) VALUES ($1,$2,'admin@example.test','test','Администратор','ADMIN',TRUE,NOW()-INTERVAL '1 day',NOW())`, adminUser, company); err != nil {
		t.Fatal(err)
	}
	foreignClient := uuid.New()
	if _, err = db.Exec(ctx, `INSERT INTO clients (id,company_id,created_by,client_type,first_name,last_name,created_at,updated_at) VALUES ($1,$2,$3,'PERSON','Другой','Клиент',NOW(),NOW())`, foreignClient, otherCompany, otherUser); err != nil {
		t.Fatal(err)
	}
	manager := token.NewTokenManager("test-secret")
	cookie, err := manager.CreateToken(user, company, "EMPLOYEE", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	mux := profileRouter(manager, clients.NewHandler(clients.NewService(clients.NewRepository(db))), auth.SaveRepoConn(db).LookupAccount)
	request := func(method, path, body string, status int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: "access-token", Value: cookie})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body.String())
		}
		return w.Body.Bytes()
	}
	request("GET", "/api/clients/", "", 200)
	request("GET", "/api/clients/"+foreignClient.String(), "", 404)
	input := fmt.Sprintf(`{"client_type":"COMPANY","first_name":" Анна ","last_name":"Петрова","company_name":"ООО Тест","email":"anna@example.test","responsible_user_id":"%s"}`, user)
	var detail clients.ClientDetail
	if err = json.Unmarshal(request("POST", "/api/clients/", input, 201), &detail); err != nil {
		t.Fatal(err)
	}
	id := detail.ID
	base := "/api/clients/" + id.String()
	var createdBy uuid.UUID
	if err = db.QueryRow(ctx, `SELECT created_by FROM clients WHERE id=$1`, id).Scan(&createdBy); err != nil {
		t.Fatal(err)
	}
	if createdBy != user {
		t.Fatal("created_by must be the signed-in employee, not the company admin")
	}
	if detail.FirstName == nil || *detail.FirstName != "Анна" || detail.Tags == nil || detail.Contacts == nil {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	request("POST", "/api/clients/", strings.Replace(input, user.String(), otherUser.String(), 1), 400)
	request("PUT", "/api/clients/"+foreignClient.String(), input, 404)
	request("DELETE", "/api/clients/"+foreignClient.String(), "", 404)
	request("PUT", base, strings.Replace(input, user.String(), inactive.String(), 1), 400)
	request("GET", "/api/v1/clients?q=ООО&client_type=COMPANY", "", 200)
	var all []clients.Client
	if err = json.Unmarshal(request("GET", "/api/v1/clients/", "", 200), &all); err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Fatalf("tenant leak or duplicate: %d", len(all))
	}
	var contact clients.Contact
	contactInput := `{"first_name":"Мария","last_name":"Соколова","is_primary":true}`
	if err = json.Unmarshal(request("POST", base+"/contacts/", contactInput, 201), &contact); err != nil {
		t.Fatal(err)
	}
	var second clients.Contact
	if err = json.Unmarshal(request("POST", base+"/contacts", `{"first_name":"Ольга","last_name":"Орлова","is_primary":true}`, 201), &second); err != nil {
		t.Fatal(err)
	}
	var primaryCount int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM contacts WHERE client_id=$1 AND is_primary`, id).Scan(&primaryCount); err != nil {
		t.Fatal(err)
	}
	if primaryCount != 1 {
		t.Fatal("multiple primary contacts")
	}
	request("PUT", base+"/contacts/"+uuid.NewString(), contactInput, 404)
	request("PUT", base, input, 200)
	if err = json.Unmarshal(request("GET", base+"/", "", 200), &detail); err != nil {
		t.Fatal(err)
	}
	if *detail.FirstName != "Анна" || len(detail.Contacts) != 1 {
		t.Fatalf("representative duplicated or not updated: %+v", detail)
	}
	request("GET", base+"/contacts", "", 200)
	request("PUT", base+"/contacts/"+contact.ID.String(), `{"first_name":"Наталья","position":"Бухгалтер"}`, 200)
	request("DELETE", base+"/contacts/"+contact.ID.String(), "", 204)
	request("DELETE", base+"/contacts/"+contact.ID.String(), "", 404)
	var comment clients.Comment
	if err = json.Unmarshal(request("POST", base+"/comments", `{"text":" Первый звонок "}`, 201), &comment); err != nil {
		t.Fatal(err)
	}
	if comment.AuthorID != user {
		t.Fatal("comment author must be the signed-in employee")
	}
	request("PUT", base+"/comments/"+comment.ID.String(), `{"text":"Договорились о встрече"}`, 200)
	if err = json.Unmarshal(request("GET", base, "", 200), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.LastComment == nil || detail.LastComment.Text != "Договорились о встрече" {
		t.Fatal("last comment not updated")
	}
	request("GET", base+"/comments/", "", 200)
	request("DELETE", base+"/comments/"+comment.ID.String(), "", 204)
	request("DELETE", base+"/comments/"+comment.ID.String(), "", 404)
	var tag, repeat clients.Tag
	if err = json.Unmarshal(request("POST", "/api/tags/", `{"name":"VIP"}`, 201), &tag); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(request("POST", "/api/v1/tags", `{"name":"vip"}`, 201), &repeat); err != nil {
		t.Fatal(err)
	}
	if tag.ID != repeat.ID {
		t.Fatal("duplicate tag")
	}
	request("PUT", base+"/tags", fmt.Sprintf(`{"tag_ids":["%s","%s"]}`, tag.ID, tag.ID), 204)
	request("PUT", base+"/tags", fmt.Sprintf(`{"tag_ids":["%s"]}`, uuid.New()), 400)
	foreignTag := uuid.New()
	if _, err = db.Exec(ctx, `INSERT INTO tags VALUES ($1,$2,'Чужой тег',NOW())`, foreignTag, otherCompany); err != nil {
		t.Fatal(err)
	}
	request("PUT", base+"/tags", fmt.Sprintf(`{"tag_ids":["%s"]}`, foreignTag), 400)
	var tags []clients.Tag
	if err = json.Unmarshal(request("GET", base+"/tags/", "", 200), &tags); err != nil {
		t.Fatal(err)
	}
	if len(tags) != 1 {
		t.Fatal("tag update did not roll back")
	}
	request("GET", "/api/users/options/", "", 403)
	employeeCookie := cookie
	cookie, err = manager.CreateToken(adminUser, company, "ADMIN", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	var users []clients.User
	if err = json.Unmarshal(request("GET", "/api/users/options/", "", 200), &users); err != nil {
		t.Fatal(err)
	}
	cookie = employeeCookie
	if len(users) != 2 {
		t.Fatal("employee list includes inactive or foreign employees")
	}
	for _, option := range users {
		if option.ID != user && option.ID != adminUser {
			t.Fatal("employee option belongs to another company or is inactive")
		}
	}
	request("GET", "/api/tags/", "", 200)
	request("PUT", base+"/tags", `{"tag_ids":[]}`, 204)
	if _, err = db.Exec(ctx, `INSERT INTO tasks (company_id,created_by,client_id,title,status,priority,created_at,updated_at) VALUES ($1,$2,$3,'Связаться','TODO','LOW',NOW(),NOW())`, company, user, id); err != nil {
		t.Fatal(err)
	}
	request("DELETE", base, "", 409)
	if _, err = db.Exec(ctx, `DELETE FROM tasks WHERE client_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	request("DELETE", base, "", 204)
	request("GET", base, "", 404)
	request("GET", base+"/contacts", "", 404)
	person := `{"client_type":"PERSON","first_name":"Иван","last_name":"Петров","description":"Тест"}`
	if err = json.Unmarshal(request("POST", "/api/v1/clients", person, 201), &detail); err != nil {
		t.Fatal(err)
	}
	request("POST", "/api/clients/"+detail.ID.String()+"/contacts", contactInput, 400)
	request("PUT", "/api/clients/"+detail.ID.String(), strings.Replace(person, "Тест", "Обновлено", 1), 200)
	request("DELETE", "/api/clients/"+detail.ID.String(), "", 204)
}
