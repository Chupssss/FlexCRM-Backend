package customerror

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestSubscriptionLimitDetails(t *testing.T) {
	err := &pgconn.PgError{
		Code: "P0001", Message: "CLIENT_LIMIT_EXCEEDED",
		Detail: `{"resource":"clients","current":1000,"limit":1000,"addon_price":29000}`,
	}
	for _, admin := range []bool{false, true} {
		w := httptest.NewRecorder()
		if !SendSubscriptionError(w, err, admin) || w.Code != http.StatusConflict {
			t.Fatalf("unexpected response: %v", w)
		}
		var body AppError
		if e := json.Unmarshal(w.Body.Bytes(), &body); e != nil || body.Code != err.Message || (body.Details != nil) != admin {
			t.Fatalf("admin=%v: %s", admin, w.Body)
		}
	}
}
