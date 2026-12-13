package users

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/mail"
	"strings"

	"FlexCRM-Backend/internal/customerror"
	"FlexCRM-Backend/internal/middleware"
	"github.com/jackc/pgx/v5/pgconn"
)

func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	account, err := h.service.GetById(r.Context(), user.User_id, user.Company_id)
	if errors.Is(err, ErrUserNotFound) || (err == nil && !account.Is_active) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if err != nil {
		http.Error(w, "failed to load account", http.StatusInternalServerError)
		return
	}
	if r.Method == http.MethodPatch {
		var input struct {
			FirstName *string `json:"first_name"`
			LastName  *string `json:"last_name"`
			Email     *string `json:"email"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		valid := true
		if input.FirstName != nil {
			*input.FirstName = strings.TrimSpace(*input.FirstName)
			valid = *input.FirstName != "" && len(*input.FirstName) <= 100
		}
		if input.LastName != nil {
			*input.LastName = strings.TrimSpace(*input.LastName)
			valid = valid && len(*input.LastName) <= 100
		}
		if input.Email != nil {
			*input.Email = strings.TrimSpace(*input.Email)
			address, err := mail.ParseAddress(*input.Email)
			valid = valid && err == nil && address.Address == *input.Email && len(*input.Email) <= 255
		}
		if !valid {
			http.Error(w, "invalid account data", http.StatusBadRequest)
			return
		}
		result, err := h.service.repo.db.Exec(r.Context(), `UPDATE users SET first_name=COALESCE($1,first_name),
 last_name=COALESCE($2,last_name),email=COALESCE($3,email),updated_at=now()
 WHERE id=$4 AND company_id=$5 AND is_active`, input.FirstName, input.LastName, input.Email, user.User_id, user.Company_id)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			customerror.SendError(w, &customerror.AppError{HTTPStatus: 409, Code: "EMAIL_EXISTS", Message: "Этот email уже используется"})
			return
		}
		if err != nil {
			http.Error(w, "failed to update account", http.StatusInternalServerError)
			return
		}
		if result.RowsAffected() == 0 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		account, err = h.service.GetById(r.Context(), user.User_id, user.Company_id)
		if err != nil {
			http.Error(w, "failed to load account", http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(account)
}
