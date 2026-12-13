package routers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"FlexCRM-Backend/internal/auth"
)

func TestAuthPaths(t *testing.T) {
	mux := http.NewServeMux()
	SetupRouter(mux, Dependencies{AuthHandler: auth.NewHandler(nil)})
	for path, want := range map[string]int{
		"/api/register": 400, "/api/login": 400, "/api/logout": 204, "/api/refresh": 401,
		"/api/register/other": 404,
	} {
		for _, suffix := range []string{"", "/"} {
			res := httptest.NewRecorder()
			mux.ServeHTTP(res, httptest.NewRequest(http.MethodPost, path+suffix, nil))
			if res.Code != want {
				t.Errorf("%s: got %d, want %d", path+suffix, res.Code, want)
			}
		}
	}
}
