package auth_test

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"FlexCRM-Backend/internal/auth"
	"FlexCRM-Backend/internal/token"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRegistrationAndRefreshSessions(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL for PostgreSQL integration test")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "auth_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA " + schema)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(cleanupCtx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	files, err := filepath.Glob("../../migrations/*.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		migration, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(migration))
	}

	handler := auth.NewHandler(auth.NewService(auth.SaveRepoConn(pool), token.NewTokenManager(uuid.NewString())))
	register := func() *httptest.ResponseRecorder {
		body := `{"company_name":"CRM","email":"admin@example.org","password":"CRM-test-password","first_name":"Ivan","last_name":"Ivanov"}`
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/register", strings.NewReader(body))
		w := httptest.NewRecorder()
		handler.Register(w, req)
		return w
	}
	refresh := func(value string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/refresh", nil)
		req.AddCookie(&http.Cookie{Name: "refresh-token", Value: value})
		w := httptest.NewRecorder()
		handler.Refresh(w, req)
		return w
	}
	checkCode := func(response *httptest.ResponseRecorder, want int) {
		t.Helper()
		if response.Code != want {
			t.Fatalf("got HTTP %d, want %d: %s", response.Code, want, response.Body)
		}
	}
	refreshCookie := func(response *httptest.ResponseRecorder) string {
		t.Helper()
		for _, cookie := range response.Result().Cookies() {
			if cookie.Name == "refresh-token" && cookie.Value != "" {
				return cookie.Value
			}
		}
		t.Fatal("response did not set a refresh token")
		return ""
	}
	assertStoredToken := func(value string) {
		t.Helper()
		hash := sha256.Sum256([]byte(value))
		var actual []byte
		if err := pool.QueryRow(ctx, "SELECT token_hash FROM refresh_tokens").Scan(&actual); err != nil {
			t.Fatal(err)
		}
		if string(actual) != string(hash[:]) {
			t.Fatal("stored refresh token hash differs from the issued token")
		}
		var count int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM refresh_tokens").Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("got %d refresh sessions, want 1", count)
		}
	}

	const rejectNewRefreshTokens = "ALTER TABLE refresh_tokens ADD CONSTRAINT reject_new_tokens CHECK (false) NOT VALID"
	const allowNewRefreshTokens = "ALTER TABLE refresh_tokens DROP CONSTRAINT reject_new_tokens"
	exec(rejectNewRefreshTokens)
	checkCode(register(), http.StatusInternalServerError)
	for _, table := range []string{"companies", "users", "billing_subscriptions", "refresh_tokens"} {
		var count int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("failed registration left %d rows in %s", count, table)
		}
	}
	exec(allowNewRefreshTokens)

	registered := register()
	checkCode(registered, http.StatusCreated)
	firstRefreshToken := refreshCookie(registered)
	assertStoredToken(firstRefreshToken)
	var adminID uuid.UUID
	err = pool.QueryRow(ctx, `
		SELECT u.id FROM users u
		JOIN billing_subscriptions s ON s.company_id = u.company_id
		JOIN refresh_tokens r ON r.user_id = u.id
		WHERE u.email = 'admin@example.org' AND u.role = 'ADMIN'
	`).Scan(&adminID)
	if err != nil {
		t.Fatal(err)
	}

	exec(rejectNewRefreshTokens)
	checkCode(refresh(firstRefreshToken), http.StatusInternalServerError)
	assertStoredToken(firstRefreshToken)
	exec(allowNewRefreshTokens)

	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			<-start
			responses <- refresh(firstRefreshToken)
		}()
	}
	close(start)
	first, second := <-responses, <-responses
	if second.Code == http.StatusNoContent {
		first, second = second, first
	}
	checkCode(first, http.StatusNoContent)
	checkCode(second, http.StatusUnauthorized)
	rotated := refreshCookie(first)
	if rotated == firstRefreshToken {
		t.Fatal("successful refresh reused the original token")
	}
	assertStoredToken(rotated)
	checkCode(refresh(firstRefreshToken), http.StatusUnauthorized)

	exec("UPDATE users SET is_active = false WHERE id = $1", adminID)
	inactive := refresh(rotated)
	checkCode(inactive, http.StatusUnauthorized)
	if len(inactive.Result().Cookies()) != 0 {
		t.Fatal("refresh set cookies for an inactive user")
	}
	assertStoredToken(rotated)
}
