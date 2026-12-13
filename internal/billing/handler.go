package billing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"

	"FlexCRM-Backend/internal/middleware"
	"FlexCRM-Backend/internal/token"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type database interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

type Handler struct{ pool *pgxpool.Pool }

func NewHandler(pool *pgxpool.Pool) *Handler { return &Handler{pool: pool} }

type apiError struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

func (e *apiError) Error() string { return e.Code }
func failure(status int, code, message string) error {
	return &apiError{Status: status, Code: code, Message: message}
}

var invalidRequest = failure(400, "VALIDATION_ERROR", "Проверьте параметры запроса")

func (h *Handler) Register(mux *http.ServeMux, tm *token.TokenManager) {
	for _, route := range []struct{ method, path string }{
		{"GET", "access"}, {"GET", "plans"}, {"GET", "subscription"}, {"GET", "payments"},
		{"GET", "orders/{id}"}, {"DELETE", "orders/{id}"}, {"POST", "trial"},
		{"POST", "quotes"}, {"POST", "orders"}, {"PUT", "auto-renew"},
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
	company := user.Company_id
	if _, err := h.pool.Exec(ctx, "SELECT billing_deactivate_due($1)", company); err != nil {
		return 0, nil, err
	}
	var role, status string
	err := h.pool.QueryRow(ctx, `SELECT u.role,a.status FROM users u JOIN billing_access a USING(company_id)
 WHERE u.company_id=$1 AND u.id=$2 AND u.is_active`, company, user.User_id).Scan(&role, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, failure(401, "UNAUTHORIZED", "Требуется авторизация")
	}
	if err != nil {
		return 0, nil, err
	}
	if path != "access" && role != "ADMIN" {
		return 0, nil, failure(403, "SUBSCRIPTION_ADMIN_REQUIRED", "Обратитесь к администратору компании")
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return h.mutate(r, path, company)
	}
	var result any
	switch path {
	case "access":
		result = map[string]any{"status": status, "can_manage": role == "ADMIN"}
	case "plans":
		result, err = plans(ctx, h.pool)
	case "subscription":
		result, err = subscription(ctx, h.pool, company)
	case "payments":
		if status == "EXPIRED" {
			return 0, nil, expired()
		}
		limit := 20
		if s := r.URL.Query().Get("limit"); s != "" {
			limit, err = strconv.Atoi(s)
			if err != nil || limit < 1 || limit > 100 {
				return 0, nil, invalidRequest
			}
		}
		result, err = payments(ctx, h.pool, company, r.URL.Query().Get("cursor"), limit)
	case "orders/{id}":
		id, e := uuid.Parse(r.PathValue("id"))
		if e != nil {
			return 0, nil, invalidRequest
		}
		result, err = order(ctx, h.pool, company, id)
	}
	if err != nil {
		return 0, nil, err
	}
	body, err := json.Marshal(result)
	return 200, body, err
}

func expired() error {
	return failure(403, "SUBSCRIPTION_EXPIRED", "Срок действия подписки закончился")
}

// Ключ и результат сохраняются в той же транзакции, что и изменение подписки.
func (h *Handler) mutate(r *http.Request, path string, company uuid.UUID) (int, []byte, error) {
	key, err := uuid.Parse(r.Header.Get("Idempotency-Key"))
	if err != nil || key == uuid.Nil {
		return 0, nil, invalidRequest
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return 0, nil, invalidRequest
	}
	ctx := r.Context()
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx)
	if err = tx.QueryRow(ctx, "SELECT company_id FROM billing_subscriptions WHERE company_id=$1 FOR UPDATE", company).Scan(&company); err != nil {
		return 0, nil, err
	}
	op := r.Method + " " + r.URL.Path
	hash := fmt.Sprintf("%x", sha256.Sum256(body))
	var prevOp, prevHash string
	var code int
	var data []byte
	err = tx.QueryRow(ctx, `SELECT operation,body_hash,http_status,response FROM billing_requests
 WHERE company_id=$1 AND request_key=$2`, company, key).Scan(&prevOp, &prevHash, &code, &data)
	if err == nil {
		if op != prevOp || hash != prevHash {
			return 0, nil, failure(409, "IDEMPOTENCY_CONFLICT", "Ключ уже использован для другого запроса")
		}
		return code, data, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, err
	}
	result, err := execute(ctx, tx, company, path, r.PathValue("id"), body)
	if err != nil {
		return 0, nil, err
	}
	data, err = json.Marshal(result)
	if err != nil {
		return 0, nil, err
	}
	code = 200
	if path == "quotes" {
		code = 201
	}
	_, err = tx.Exec(ctx, `INSERT INTO billing_requests(company_id,request_key,operation,body_hash,http_status,response)
 VALUES($1,$2,$3,$4,$5,$6)`, company, key, op, hash, code, data)
	if err != nil {
		return 0, nil, err
	}
	return code, data, tx.Commit(ctx)
}

func decode(body []byte, target any) bool {
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	return d.Decode(target) == nil && d.Decode(new(any)) == io.EOF
}

func execute(ctx context.Context, tx pgx.Tx, company uuid.UUID, path, rawID string, body []byte) (any, error) {
	var status string
	if err := tx.QueryRow(ctx, "SELECT status FROM billing_access WHERE company_id=$1", company).Scan(&status); err != nil {
		return nil, err
	}
	switch path {
	case "trial":
		if len(body) > 0 {
			return nil, invalidRequest
		}
		if status != "NO_SUBSCRIPTION" {
			return nil, failure(409, "TRIAL_ALREADY_USED", "Пробный период недоступен")
		}
		_, err := tx.Exec(ctx, `INSERT INTO billing_periods(company_id,plan_id,cycle,cycle_start,starts_at,ends_at)
 SELECT $1,id,'TRIAL',now(),now(),now()+interval '336 hours' FROM billing_plans WHERE code='TEAM'`, company)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, "UPDATE billing_subscriptions SET revision=revision+1 WHERE company_id=$1", company); err != nil {
			return nil, err
		}
		return subscription(ctx, tx, company)
	case "quotes":
		var req QuoteRequest
		if !decode(body, &req) {
			return nil, invalidRequest
		}
		return quote(ctx, tx, company, req)
	case "orders":
		var req struct {
			ID uuid.UUID `json:"quote_id"`
		}
		if !decode(body, &req) || req.ID == uuid.Nil {
			return nil, invalidRequest
		}
		return confirm(ctx, tx, company, req.ID)
	case "orders/{id}":
		if status == "EXPIRED" {
			return nil, expired()
		}
		id, err := uuid.Parse(rawID)
		if err != nil || len(body) > 0 {
			return nil, invalidRequest
		}
		return cancelOrder(ctx, tx, company, id)
	case "auto-renew":
		var req struct {
			Enabled *bool `json:"auto_renew"`
		}
		if !decode(body, &req) || req.Enabled == nil {
			return nil, invalidRequest
		}
		if status == "EXPIRED" {
			return nil, expired()
		}
		tag, err := tx.Exec(ctx, `UPDATE billing_subscriptions SET auto_renew=$2 WHERE company_id=$1
 AND (NOT $2 OR renewal_method_ref IS NOT NULL) AND EXISTS
 (SELECT 1 FROM billing_periods WHERE company_id=$1 AND cycle<>'TRIAL' AND ends_at>now())`, company, *req.Enabled)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, failure(409, "PAYMENT_METHOD_REQUIRED", "Требуется оплаченная подписка и способ оплаты")
		}
		return req, nil
	}
	return nil, invalidRequest
}
