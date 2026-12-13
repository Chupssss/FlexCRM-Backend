package users

import (
	"FlexCRM-Backend/internal/customerror"
	"FlexCRM-Backend/internal/middleware"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{
		service: service,
	}
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	currentUser, ok := middleware.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	if currentUser.Role != "ADMIN" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	var req CreateUserRequest

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	createdUser, err := h.service.Create(
		r.Context(),
		currentUser.Company_id,
		req,
	)
	if err != nil {
		if customerror.SendSubscriptionError(w, err, true) {
			return
		}
		if errors.Is(err, ErrInvalidUserData) {
			http.Error(w, "invalid user data", http.StatusBadRequest)
			return
		}

		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_email_key" {
			customerror.SendError(w, &customerror.AppError{HTTPStatus: http.StatusConflict, Code: "EMAIL_ALREADY_EXISTS", Message: "Пользователь с таким email уже зарегистрирован"})
			return
		}
		log.Printf("users.Create error: %v", err)
		http.Error(w, "failed to create user", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)

	if err := json.NewEncoder(w).Encode(createdUser); err != nil {
		log.Printf("failed to encode user: %v", err)
	}
}
func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	currentUser, ok := middleware.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	if currentUser.Role != "ADMIN" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	userID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "invalid user id", http.StatusBadRequest)
		return
	}

	var req UpdateUserRequest

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	updatedUser, err := h.service.Update(
		r.Context(),
		userID,
		currentUser.Company_id,
		req,
	)
	if err != nil {
		if customerror.SendSubscriptionError(w, err, true) {
			return
		}
		switch {
		case errors.Is(err, ErrUserNotFound):
			http.Error(w, "user not found", http.StatusNotFound)
		case errors.Is(err, ErrAdminProtected):
			http.Error(w, "admin role and status are protected", http.StatusForbidden)
		case errors.Is(err, ErrInvalidUserData):
			http.Error(w, "invalid user data", http.StatusBadRequest)
		default:
			http.Error(w, "failed to update user", http.StatusInternalServerError)
		}
		return
	}

	w.Header().Set("Content-Type", "application/json")

	if err := json.NewEncoder(w).Encode(updatedUser); err != nil {
		log.Printf("failed to encode user: %v", err)
	}
}
func (h *Handler) GetAll(w http.ResponseWriter, r *http.Request) {
	currentUser, ok := middleware.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	users, err := h.service.GetAll(
		r.Context(), currentUser.Company_id,
	)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		if encodeErr := json.NewEncoder(w).Encode(map[string]string{
			"code":    "INTERNAL_ERROR",
			"message": "Не удалось получить список сотрудников",
		}); encodeErr != nil {
			log.Printf("failed to encode users error response: %v", encodeErr)
		}
		return
	}

	w.Header().Set("Content-Type", "application/json")

	if err := json.NewEncoder(w).Encode(users); err != nil {
		log.Printf("failed to encode users response: %v", err)
		return
	}
}
func (h *Handler) GetById(w http.ResponseWriter, r *http.Request) {
	currentUser, ok := middleware.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "invalid user id", http.StatusBadRequest)
		return
	}
	user, err := h.service.GetById(
		r.Context(),
		id,
		currentUser.Company_id,
	)
	if err != nil {
		switch {
		case errors.Is(err, ErrUserNotFound):
			http.Error(w, "user not found", http.StatusNotFound)
		case errors.Is(err, ErrInvalidUserData):
			http.Error(w, "invalid user id", http.StatusBadRequest)
		default:
			http.Error(w, "failed to get user", http.StatusInternalServerError)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(user); err != nil {
		http.Error(
			w, "failed to encode response",
			http.StatusInternalServerError,
		)
		return

	}

}
