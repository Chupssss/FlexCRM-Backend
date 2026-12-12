package routers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"FlexCRM-Backend/internal/auth"
	"FlexCRM-Backend/internal/routers"
	"FlexCRM-Backend/internal/token"
	"FlexCRM-Backend/internal/users"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAccountsPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run account HTTP tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	schema := "accounts_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := db.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	cfg, err := pgxpool.ParseConfig(dsn)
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

	authRepo := auth.SaveRepoConn(pool)
	manager := token.NewTokenManager("test-secret")
	service := auth.NewService(authRepo, manager)
	delivered := make(chan string, 1)
	service.StartPasswordReset(ctx, func(ctx context.Context, email, token string) error {
		select {
		case delivered <- email + " " + token:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	mux := http.NewServeMux()
	routers.SetupRouter(mux, routers.Dependencies{
		AuthHandler: auth.NewHandler(service), Tokenmanager: manager, LookupAccount: authRepo.LookupAccount,
		UsersHandler: users.NewHandler(users.NewService(users.NewRepository(pool))),
	})

	call := func(method, path, body string, status int, code string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, status, res.Body)
		}
		if code != "" {
			var data struct{ Code, Message string }
			mediaType, _, _ := mime.ParseMediaType(res.Header().Get("Content-Type"))
			if err := json.Unmarshal(res.Body.Bytes(), &data); err != nil || data.Code != code || data.Message == "" ||
				mediaType != "application/json" {
				t.Fatalf("%s %s: invalid JSON error: %s", method, path, res.Body)
			}
		}
		return res
	}

	admin := call("POST", "/api/register", `{"company_name":"CRM","first_name":"Ada","last_name":"Admin","email":"admin@example.com","password":"Adminpass1"}`, 201, "").Result().Cookies()
	const email = "staff@example.com"
	const password = "Password1"
	staffBody := func(email, password string) string {
		return fmt.Sprintf(`{"first_name":"Sam","last_name":"Staff","email":%q,"password":%q,"role":"MANAGER"}`, email, password)
	}
	call("POST", "/api/users", staffBody("invalid", password), 400, "INVALID_EMAIL", admin...)
	call("POST", "/api/users", staffBody(email, "weakpassword"), 400, "INVALID_PASSWORD", admin...)
	unicodePassword := "Aa1b" + strings.Repeat("ж", 34)
	call("POST", "/api/users", staffBody(email, unicodePassword+"ж"), 400, "INVALID_PASSWORD", admin...)
	created := call("POST", "/api/users", staffBody(email, unicodePassword), 201, "", admin...)
	var staff users.User
	if err := json.Unmarshal(created.Body.Bytes(), &staff); err != nil || staff.ID == uuid.Nil {
		t.Fatal("missing user id")
	}
	for _, path := range []string{"/api/users", "/api/register/user"} {
		duplicate := call("POST", path, staffBody(email, password), 409, "EMAIL_ALREADY_EXISTS", admin...)
		if !strings.Contains(duplicate.Body.String(), "Email уже используется") {
			t.Fatal("incorrect conflict message")
		}
	}
	idPath := "/api/users/" + staff.ID.String()
	call("PATCH", idPath, `{"firstName":"Changed","first_name":"Wrong"}`, 400, "INVALID_REQUEST_BODY", admin...)
	call("PATCH", idPath, `{"firstName":"Changed"} {}`, 400, "INVALID_REQUEST_BODY", admin...)
	unchanged := call("GET", idPath, "", 200, "", admin...)
	if !strings.Contains(unchanged.Body.String(), `"First_Name":"Sam"`) {
		t.Fatal("invalid patch changed name")
	}

	login := func(email, password string) []*http.Cookie {
		t.Helper()
		return call("POST", "/api/login", fmt.Sprintf(`{"email":%q,"password":%q}`, email, password), 200, "").Result().Cookies()
	}
	access := login(email, unicodePassword)
	call("GET", "/api/users", "", 200, "", access...)
	call("PATCH", idPath, `{"role":"EMPLOYEE"}`, 200, "", admin...)
	for _, path := range []string{"/api/users", idPath, "/api/v1/users/" + staff.ID.String(), "/api/users/options"} {
		call("GET", path, "", 403, "FORBIDDEN", access...)
	}
	me := call("GET", "/api/me", "", 200, "", access...)
	if !strings.Contains(me.Body.String(), `"Role":"EMPLOYEE"`) || strings.Contains(me.Body.String(), "Password") || !strings.Contains(me.Body.String(), email) {
		t.Fatalf("unexpected profile: %s", me.Body)
	}
	call("PATCH", idPath, `{"isActive":false}`, 200, "", admin...)
	call("GET", "/api/me", "", 403, "USER_INACTIVE", access...)
	call("POST", "/api/refresh", "", 401, "INVALID_REFRESH_TOKEN", access...)
	call("PATCH", idPath, `{"isActive":true}`, 200, "", admin...)
	call("GET", "/api/me", "", 401, "UNAUTHORIZED", access...)

	access = login(email, unicodePassword)
	old := access
	access = call("POST", "/api/refresh", "", 204, "", access...).Result().Cookies()
	call("POST", "/api/refresh", "", 401, "INVALID_REFRESH_TOKEN", old...)

	emailChange := func(email, password string) string {
		return fmt.Sprintf(`{"email":%q,"currentPassword":%q}`, email, password)
	}
	call("PATCH", "/api/me/email", emailChange("admin@example.com", unicodePassword), 409, "EMAIL_ALREADY_EXISTS", access...)
	call("PATCH", "/api/me/email", emailChange("new@example.com", "wrong"), 403, "INVALID_CURRENT_PASSWORD", access...)
	call("PATCH", "/api/me/email", emailChange("new@example.com", unicodePassword), 204, "", access...)
	call("GET", "/api/me", "", 401, "UNAUTHORIZED", access...)
	call("POST", "/api/refresh", "", 401, "INVALID_REFRESH_TOKEN", access...)
	access = login("new@example.com", unicodePassword)
	call("PATCH", "/api/me/password", fmt.Sprintf(`{"currentPassword":%q,"newPassword":%q}`, unicodePassword, password), 204, "", access...)
	call("POST", "/api/refresh", "", 401, "INVALID_REFRESH_TOKEN", access...)
	access = login("new@example.com", password)

	call("POST", "/api/auth/forgot-password", `{"email":"missing@example.com"}`, 202, "")
	call("POST", "/api/auth/forgot-password", `{"email":"new@example.com"}`, 202, "")
	var resetToken string
	select {
	case message := <-delivered:
		recipient, token, ok := strings.Cut(message, " ")
		if !ok || recipient != "new@example.com" {
			t.Fatal("reset delivery used the wrong account")
		}
		resetToken = token
	case <-time.After(5 * time.Second):
		t.Fatal("reset message was not delivered")
	}

	reset := fmt.Sprintf(`{"token":%q,"newPassword":"Recovered1"}`, resetToken)
	exec("UPDATE password_resets SET expires_at = NOW() - INTERVAL '1 second'")
	call("POST", "/api/auth/reset-password", reset, 400, "INVALID_RESET_TOKEN")
	exec("UPDATE password_resets SET expires_at = NOW() + INTERVAL '1 minute'")
	call("POST", "/api/auth/reset-password", reset, 204, "")
	call("POST", "/api/auth/reset-password", reset, 400, "INVALID_RESET_TOKEN")
	call("GET", "/api/me", "", 401, "UNAUTHORIZED", access...)
	call("POST", "/api/refresh", "", 401, "INVALID_REFRESH_TOKEN", access...)
	call("GET", "/api/me", "", 200, "", login("new@example.com", "Recovered1")...)
}
