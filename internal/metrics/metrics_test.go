package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMetrics(t *testing.T) {
	handler, metrics := New(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("GET", "/api/clients/private-id", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status: %d", response.Code)
	}
	scrape := httptest.NewRecorder()
	metrics.ServeHTTP(scrape, httptest.NewRequest("GET", "/metrics", nil))
	body := scrape.Body.String()
	for _, value := range []string{
		`http_requests_total{code="503",method="get"} 1`,
		`http_request_duration_seconds_count{method="get"} 1`,
		"go_goroutines",
	} {
		if !strings.Contains(body, value) {
			t.Errorf("missing metric: %s", value)
		}
	}
	if strings.Contains(body, "private-id") {
		t.Fatal("request path leaked into metrics")
	}
}
