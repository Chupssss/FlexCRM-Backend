package health

import (
	"context"
	"net/http"
	"time"
)

type Handler struct {
	healthservice *Service
}

func (h *Handler) Ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := h.healthservice.repo.Repo.Ping(ctx); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("OK"))
}

// Создание хэндлера, содержащего сервисы
func NewHandler(healthserv *Service) *Handler {
	return &Handler{healthservice: healthserv}
}

// Функция проверки состояния сервера
func (h *Handler) HealthCheck(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("OK"))
}
