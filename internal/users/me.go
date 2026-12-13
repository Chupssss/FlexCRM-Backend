package users

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/mail"
	"strings"
	"unicode/utf8"

	"FlexCRM-Backend/internal/customerror"
	"FlexCRM-Backend/internal/middleware"
	"github.com/jackc/pgx/v5/pgconn"
)

// Me permits only identity and contact fields of the authenticated account.
func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	u, ok := middleware.UserFromContext(r.Context())
	if !ok {
		customerror.SendError(w, &customerror.AppError{HTTPStatus: 401, Code: "UNAUTHORIZED", Message: "Требуется авторизация"})
		return
	}
	user, err := h.service.GetById(r.Context(), u.User_id, u.Company_id)
	if errors.Is(err, ErrUserNotFound) || err == nil && !user.Is_active {
		customerror.SendError(w, &customerror.AppError{HTTPStatus: 401, Code: "UNAUTHORIZED", Message: "Требуется авторизация"})
		return
	}
	if err != nil {
		customerror.SendError(w, &customerror.AppError{HTTPStatus: 500, Code: "INTERNAL_ERROR", Message: "Не удалось загрузить аккаунт"})
		return
	}
	if r.Method == http.MethodPatch {
		var req struct {
			First *string `json:"first_name"`
			Last  *string `json:"last_name"`
			Email *string `json:"email"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		d.DisallowUnknownFields()
		bad := func() {
			customerror.SendError(w, &customerror.AppError{HTTPStatus: 400, Code: "VALIDATION_ERROR", Message: "Проверьте имя и email"})
		}
		if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF || (req.First == nil && req.Last == nil && req.Email == nil) {
			bad()
			return
		}
		if req.First != nil {
			value := strings.TrimSpace(*req.First)
			if value == "" || utf8.RuneCountInString(value) > 100 || strings.ContainsRune(value, 0) {
				bad()
				return
			}
			req.First = &value
		}
		if req.Last != nil {
			value := strings.TrimSpace(*req.Last)
			if utf8.RuneCountInString(value) > 100 || strings.ContainsRune(value, 0) {
				bad()
				return
			}
			req.Last = &value
		}
		if req.Email != nil {
			value := strings.TrimSpace(*req.Email)
			address, e := mail.ParseAddress(value)
			if e != nil || address.Address != value || len(value) > 255 {
				bad()
				return
			}
			req.Email = &value
		}
		// Active check is repeated in the mutation to handle concurrent deactivation.
		tag, e := h.service.repo.db.Exec(r.Context(), `UPDATE users SET first_name=COALESCE($3,first_name),last_name=COALESCE($4,last_name),email=COALESCE($5,email),updated_at=now()
 WHERE id=$1 AND company_id=$2 AND is_active`, u.User_id, u.Company_id, req.First, req.Last, req.Email)
		if e != nil {
			var pe *pgconn.PgError
			if errors.As(e, &pe) && pe.Code == "23505" && pe.ConstraintName == "users_email_key" {
				customerror.SendError(w, &customerror.AppError{HTTPStatus: 409, Code: "EMAIL_ALREADY_EXISTS", Message: "Пользователь с таким email уже зарегистрирован"})
				return
			}
			customerror.SendError(w, &customerror.AppError{HTTPStatus: 500, Code: "INTERNAL_ERROR", Message: "Не удалось сохранить аккаунт"})
			return
		}
		if tag.RowsAffected() == 0 {
			customerror.SendError(w, &customerror.AppError{HTTPStatus: 401, Code: "UNAUTHORIZED", Message: "Требуется авторизация"})
			return
		}
		user, err = h.service.GetById(r.Context(), u.User_id, u.Company_id)
		if err != nil {
			customerror.SendError(w, &customerror.AppError{HTTPStatus: 500, Code: "INTERNAL_ERROR", Message: "Не удалось загрузить аккаунт"})
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(user)
}
