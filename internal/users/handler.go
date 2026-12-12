package users

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"FlexCRM-Backend/internal/credentials"
	"FlexCRM-Backend/internal/customerror"
	"FlexCRM-Backend/internal/middleware"

	"github.com/google/uuid"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	current, ok := staffAccess(w, r, true)
	if !ok {
		return
	}
	var req CreateUserRequest
	if customerror.DecodeObject(w, r, &req) != nil {
		sendError(w, 400, "INVALID_REQUEST_BODY", "Проверьте поля и формат JSON")
		return
	}
	user, err := h.service.Create(r.Context(), current.Company_id, req)
	respond(w, http.StatusCreated, user, err)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	current, ok := staffAccess(w, r, true)
	if !ok {
		return
	}
	id, ok := userID(w, r)
	if !ok {
		return
	}
	var req UpdateUserRequest
	if customerror.DecodeObject(w, r, &req) != nil {
		sendError(w, 400, "INVALID_REQUEST_BODY", "Допустимые поля JSON: firstName, lastName, role, isActive")
		return
	}
	user, err := h.service.Update(r.Context(), id, current.Company_id, req)
	respond(w, http.StatusOK, user, err)
}

func (h *Handler) GetAll(w http.ResponseWriter, r *http.Request) {
	current, ok := staffAccess(w, r, false)
	if !ok {
		return
	}
	records, err := h.service.GetAll(r.Context(), current.Company_id)
	respond(w, http.StatusOK, records, err)
}

func (h *Handler) GetById(w http.ResponseWriter, r *http.Request) {
	current, ok := staffAccess(w, r, false)
	if !ok {
		return
	}
	id, ok := userID(w, r)
	if !ok {
		return
	}
	user, err := h.service.GetById(r.Context(), id, current.Company_id)
	respond(w, http.StatusOK, user, err)
}

func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	current, ok := middleware.UserFromContext(r.Context())
	if !ok {
		sendError(w, 401, "UNAUTHORIZED", "Требуется авторизация")
		return
	}
	user, err := h.service.GetById(r.Context(), current.User_id, current.Company_id)
	w.Header().Set("Cache-Control", "no-store")
	respond(w, http.StatusOK, user, err)
}

func staffAccess(w http.ResponseWriter, r *http.Request, adminOnly bool) (middleware.CurrentUser, bool) {
	current, ok := middleware.UserFromContext(r.Context())
	if !ok {
		sendError(w, 401, "UNAUTHORIZED", "Требуется авторизация")
		return current, false
	}
	if !current.CanReadStaff() || (adminOnly && current.Role != "ADMIN") {
		sendError(w, 403, "FORBIDDEN", "Недостаточно прав для работы со списком сотрудников")
		return current, false
	}
	return current, true
}

func userID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil || id == uuid.Nil {
		sendError(w, 400, "INVALID_USER_ID", "Некорректный идентификатор пользователя")
		return uuid.Nil, false
	}
	return id, true
}

func respond(w http.ResponseWriter, status int, value any, err error) {
	switch {
	case errors.Is(err, ErrUserNotFound):
		sendError(w, 404, "USER_NOT_FOUND", "Пользователь не найден")
	case errors.Is(err, ErrAdminProtected):
		sendError(w, 403, "ADMIN_PROTECTED", "Роль и статус администратора защищены")
	case errors.Is(err, ErrInvalidUserData):
		sendError(w, 400, "VALIDATION_ERROR", "Проверьте имя, фамилию и роль пользователя")
	case errors.Is(err, credentials.ErrEmail):
		sendError(w, 400, "INVALID_EMAIL", err.Error())
	case errors.Is(err, credentials.ErrPassword):
		sendError(w, 400, "INVALID_PASSWORD", err.Error())
	case errors.Is(err, credentials.ErrEmailInUse):
		sendError(w, 409, "EMAIL_ALREADY_EXISTS", credentials.ErrEmailInUse.Error())
	case err != nil:
		log.Printf("users request failed: %v", err)
		sendError(w, 500, "INTERNAL_ERROR", "Не удалось выполнить операцию с пользователем")
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if err := json.NewEncoder(w).Encode(value); err != nil {
			log.Printf("encode user response: %v", err)
		}
	}
}

func sendError(w http.ResponseWriter, status int, code, message string) {
	customerror.SendError(w, &customerror.AppError{HTTPStatus: status, Code: code, Message: message})
}
