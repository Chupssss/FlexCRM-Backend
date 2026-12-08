package deals

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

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

func (h *Handler) GetBoard(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.UserFromContext(r.Context())
	if !ok || user.User_id == uuid.Nil || user.Company_id == uuid.Nil {
		customerror.SendError(w, &customerror.AppError{
			HTTPStatus: http.StatusUnauthorized,
			Code:       "UNAUTHORIZED",
			Message:    "Требуется авторизация",
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	board, err := h.service.GetBoard(ctx, user.Company_id)
	if err != nil {
		log.Printf("deals: get board: %v", err)
		customerror.SendError(w, &customerror.AppError{
			HTTPStatus: http.StatusInternalServerError,
			Code:       "INTERNAL_ERROR",
			Message:    "Не удалось получить Kanban-доску сделок",
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(board); err != nil {
		log.Printf("deals: encode board: %v", err)
	}
}
