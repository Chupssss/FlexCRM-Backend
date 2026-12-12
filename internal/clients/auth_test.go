package clients_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"FlexCRM-Backend/internal/clients"
	"FlexCRM-Backend/internal/token"
)

func TestClientRoutesRequireLogin(t *testing.T) {
	mux := profileRouter(token.NewTokenManager("test-secret"), clients.NewHandler(nil))
	for _, path := range []string{"/api/v1/clients", "/api/v1/clients/"} {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest("GET", path, nil))
		if response.Code != http.StatusNotFound {
			t.Errorf("removed route %s: got %d", path, response.Code)
		}
	}
	id := "11111111-1111-1111-1111-111111111111"
	routes := []struct{ method, path string }{
		{"GET", ""}, {"POST", ""}, {"GET", "/" + id}, {"PUT", "/" + id}, {"DELETE", "/" + id},
		{"GET", "/" + id + "/contacts"}, {"POST", "/" + id + "/contacts"},
		{"PUT", "/" + id + "/contacts/" + id}, {"DELETE", "/" + id + "/contacts/" + id},
		{"GET", "/" + id + "/comments"}, {"POST", "/" + id + "/comments"},
		{"PUT", "/" + id + "/comments/" + id}, {"DELETE", "/" + id + "/comments/" + id},
		{"GET", "/" + id + "/tags"}, {"PUT", "/" + id + "/tags"},
	}
	for _, prefix := range []string{"/api/clients"} {
		for _, route := range routes {
			for _, suffix := range []string{"", "/"} {
				request := httptest.NewRequest(route.method, prefix+route.path+suffix, nil)
				response := httptest.NewRecorder()
				mux.ServeHTTP(response, request)
				if response.Code != http.StatusUnauthorized {
					t.Errorf("%s %s: got %d", route.method, request.URL.Path, response.Code)
				}
			}
		}
	}
	for _, prefix := range []string{"/api", "/api/v1"} {
		for _, route := range []struct{ method, path string }{
			{"GET", "/tags"}, {"POST", "/tags"}, {"GET", "/users/options"},
		} {
			for _, suffix := range []string{"", "/"} {
				response := httptest.NewRecorder()
				mux.ServeHTTP(response, httptest.NewRequest(route.method, prefix+route.path+suffix, nil))
				if response.Code != http.StatusUnauthorized {
					t.Errorf("%s: got %d", route.path, response.Code)
				}
			}
		}
	}
}
