package billing

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"

	"FlexCRM-Backend/internal/middleware"
	"FlexCRM-Backend/internal/token"

	"github.com/google/uuid"
)

type Handler struct{ service *Service }

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

func (h *Handler) Register(mux *http.ServeMux, tm *token.TokenManager) {
	for _, route := range []struct{ method, path string }{
		{"GET", "access"}, {"GET", "plans"}, {"GET", "subscription"}, {"GET", "payments"},
		{"GET", "orders/{id}"}, {"DELETE", "orders/{id}"}, {"POST", "trial"},
		{"POST", "quotes"}, {"POST", "orders"}, {"PUT", "auto-renew"}, {"POST", "test/finish-trial"},
	} {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			r.Body = http.MaxBytesReader(w, r.Body, 65536)
			status, body, err := h.handle(r, route.path)
			if err != nil {
				var problem *apiError
				if !errors.As(err, &problem) {
					log.Printf("billing %s: %v", route.path, err)
					problem = &apiError{Status: 500, Code: "INTERNAL_ERROR", Message: "Внутренняя ошибка сервера"}
				}
				status = problem.Status
				body, _ = json.Marshal(problem)
			}
			w.WriteHeader(status)
			_, _ = w.Write(body)
		})
		mux.Handle(route.method+" /api/v1/billing/"+route.path, middleware.Auth(tm)(handler))
	}
}

func (h *Handler) handle(r *http.Request, path string) (int, []byte, error) {
	ctx := r.Context()
	user, _ := middleware.UserFromContext(ctx)
	actor := Actor{CompanyID: user.Company_id, UserID: user.User_id}
	role, status, err := h.service.authorize(ctx, actor, path)
	if err != nil {
		return 0, nil, err
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		cmd, err := parseCommand(r, path)
		if err != nil {
			return 0, nil, err
		}
		return h.service.mutate(ctx, actor.CompanyID, cmd)
	}
	q := readQuery{Limit: r.URL.Query().Get("limit"), Cursor: r.URL.Query().Get("cursor")}
	if path == "orders/{id}" {
		q.ID, err = uuid.Parse(r.PathValue("id"))
		if err != nil {
			return 0, nil, invalidRequest
		}
	}
	result, err := h.service.read(ctx, actor.CompanyID, path, role, status, q)
	if err != nil {
		return 0, nil, err
	}
	body, err := json.Marshal(result)
	return 200, body, err
}

func parseCommand(r *http.Request, path string) (command, error) {
	cmd := command{Resource: path, Operation: r.Method + " " + r.URL.Path}
	var err error
	cmd.Key, err = uuid.Parse(r.Header.Get("Idempotency-Key"))
	if err != nil || cmd.Key == uuid.Nil {
		return cmd, invalidRequest
	}
	cmd.Body, err = io.ReadAll(r.Body)
	if err != nil {
		return cmd, invalidRequest
	}
	cmd.RawID = r.PathValue("id")
	return cmd, nil
}
