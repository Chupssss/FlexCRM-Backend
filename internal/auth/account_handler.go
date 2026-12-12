package auth

import (
	"errors"
	"log"
	"net/http"

	"FlexCRM-Backend/internal/credentials"
	"FlexCRM-Backend/internal/customerror"
	"FlexCRM-Backend/internal/middleware"
)

func (h *Handler) ChangeEmail(w http.ResponseWriter, r *http.Request) {
	current, ok := middleware.UserFromContext(r.Context())
	if !ok {
		sendAccountError(w, errStaleSession)
		return
	}
	var req struct {
		Email           string `json:"email"`
		CurrentPassword string `json:"currentPassword"`
	}
	if customerror.DecodeObject(w, r, &req) != nil || req.CurrentPassword == "" {
		invalidAccountBody(w)
		return
	}
	if err := h.service.ChangeEmail(r.Context(), current, req.Email, req.CurrentPassword); err != nil {
		sendAccountError(w, err)
		return
	}
	clearCookies(w)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	current, ok := middleware.UserFromContext(r.Context())
	if !ok {
		sendAccountError(w, errStaleSession)
		return
	}
	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if customerror.DecodeObject(w, r, &req) != nil || req.CurrentPassword == "" {
		invalidAccountBody(w)
		return
	}
	if err := h.service.ChangePassword(r.Context(), current, req.CurrentPassword, req.NewPassword); err != nil {
		sendAccountError(w, err)
		return
	}
	clearCookies(w)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ForgotPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if customerror.DecodeObject(w, r, &req) != nil {
		invalidAccountBody(w)
		return
	}
	if err := h.service.RequestPasswordReset(req.Email); err != nil {
		sendAccountError(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) ResetPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token       string `json:"token"`
		NewPassword string `json:"newPassword"`
	}
	if customerror.DecodeObject(w, r, &req) != nil || req.Token == "" {
		invalidAccountBody(w)
		return
	}
	if err := h.service.ResetPassword(r.Context(), req.Token, req.NewPassword); err != nil {
		sendAccountError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func clearCookies(w http.ResponseWriter) {
	for _, name := range []string{"access-token", "refresh-token"} {
		http.SetCookie(w, &http.Cookie{Name: name, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
}

func invalidAccountBody(w http.ResponseWriter) {
	accountError(w, 400, "INVALID_REQUEST_BODY", "Проверьте поля и формат JSON")
}

func sendAccountError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, credentials.ErrEmail):
		accountError(w, 400, "INVALID_EMAIL", err.Error())
	case errors.Is(err, credentials.ErrPassword):
		accountError(w, 400, "INVALID_PASSWORD", err.Error())
	case errors.Is(err, credentials.ErrEmailInUse):
		accountError(w, 409, "EMAIL_ALREADY_EXISTS", credentials.ErrEmailInUse.Error())
	case errors.Is(err, ErrInvalidRegistration), errors.Is(err, ErrInvalidRole):
		accountError(w, 400, "VALIDATION_ERROR", "Проверьте данные пользователя")
	case errors.Is(err, ErrDifferentPass):
		accountError(w, 403, "INVALID_CURRENT_PASSWORD", "Неверный текущий пароль")
	case errors.Is(err, errStaleSession):
		accountError(w, 401, "UNAUTHORIZED", "Необходимо повторно войти в систему")
	case errors.Is(err, errInvalidReset):
		accountError(w, 400, "INVALID_RESET_TOKEN", "Ссылка для сброса пароля недействительна или устарела")
	case errors.Is(err, errResetUnavailable):
		accountError(w, 503, "PASSWORD_RESET_UNAVAILABLE", "Восстановление пароля временно недоступно")
	default:
		log.Printf("account request failed: %v", err)
		accountError(w, 500, "INTERNAL_ERROR", "Не удалось выполнить операцию с профилем")
	}
}

func accountError(w http.ResponseWriter, status int, code, message string) {
	customerror.SendError(w, &customerror.AppError{HTTPStatus: status, Code: code, Message: message})
}
