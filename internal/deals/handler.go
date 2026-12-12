package deals

import (
	"context"
	"encoding/json"
	"errors"
	"io"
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
	companyID, ok := dealCompanyID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	board, err := h.service.GetBoard(ctx, companyID)
	if err != nil {
		log.Printf("deals: get board: %v", err)
		sendDealError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Не удалось получить Kanban-доску сделок")
		return
	}
	writeDealJSON(w, board)
}
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.UserFromContext(r.Context())
	if !ok || user.User_id == uuid.Nil || user.Company_id == uuid.Nil {
		sendDealError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Требуется авторизация")
		return
	}

	var input *CreateDealRequest
	if !readDealJSON(w, r, &input) {
		return
	}
	if input == nil {
		sendDealError(w, http.StatusBadRequest, "INVALID_REQUEST_BODY", "Ожидается JSON-объект")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	deal, err := h.service.Create(ctx, user.Company_id, user.User_id, *input)
	if err != nil {
		handleMutationError(w, err)
		return
	}

	writeDealJSONStatus(w, http.StatusCreated, deal)
}
func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	companyID, id, ok := dealTarget(w, r)
	if !ok {
		return
	}
	var input UpdateRequest
	if !readDealJSON(w, r, &input) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	deal, err := h.service.Update(ctx, companyID, id, input)
	if err != nil {
		handleMutationError(w, err)
		return
	}
	writeDealJSON(w, deal)
}

func (h *Handler) MoveStage(w http.ResponseWriter, r *http.Request) {
	companyID, id, ok := dealTarget(w, r)
	if !ok {
		return
	}
	var input MoveStageRequest
	if !readDealJSON(w, r, &input) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	deal, err := h.service.MoveStage(ctx, companyID, id, input.StageID)
	if err != nil {
		handleMutationError(w, err)
		return
	}
	writeDealJSON(w, deal)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	companyID, id, ok := dealTarget(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	if err := h.service.Delete(ctx, companyID, id); err != nil {
		handleMutationError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func dealCompanyID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	user, ok := middleware.UserFromContext(r.Context())
	if !ok || user.User_id == uuid.Nil || user.Company_id == uuid.Nil {
		sendDealError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Требуется авторизация")
		return uuid.Nil, false
	}
	return user.Company_id, true
}

func dealTarget(w http.ResponseWriter, r *http.Request) (uuid.UUID, uuid.UUID, bool) {
	companyID, ok := dealCompanyID(w, r)
	if !ok {
		return uuid.Nil, uuid.Nil, false
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil || id == uuid.Nil {
		sendDealError(w, http.StatusBadRequest, "INVALID_DEAL_ID", "Идентификатор сделки должен быть UUID")
		return uuid.Nil, uuid.Nil, false
	}
	return companyID, id, true
}

func readDealJSON(w http.ResponseWriter, r *http.Request, input any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(input); err != nil {
		sendDealError(w, http.StatusBadRequest, "INVALID_REQUEST_BODY", "Некорректное тело запроса")
		return false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		sendDealError(w, http.StatusBadRequest, "INVALID_REQUEST_BODY", "В запросе должен быть один JSON-объект")
		return false
	}
	return true
}

func writeDealJSON(w http.ResponseWriter, data any) {
	writeDealJSONStatus(w, http.StatusOK, data)
}

func writeDealJSONStatus(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("deals: encode response: %v", err)
	}
}

func sendDealError(w http.ResponseWriter, status int, code, message string) {
	customerror.SendError(w, &customerror.AppError{HTTPStatus: status, Code: code, Message: message})
}

func handleMutationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errInvalidDealData):
		sendDealError(w, http.StatusBadRequest, "INVALID_DEAL_DATA", "Проверьте значения полей сделки")
	case errors.Is(err, errDealNotFound):
		sendDealError(w, http.StatusNotFound, "DEAL_NOT_FOUND", "Сделка не найдена")
	case errors.Is(err, errRelatedNotFound):
		sendDealError(w, http.StatusNotFound, "RELATED_ENTITY_NOT_FOUND", "Один из выбранных объектов не найден")
	case errors.Is(err, errLinkedTasks):
		sendDealError(w, http.StatusConflict, "DEAL_HAS_LINKED_TASKS", "К сделке привязаны задачи")
	default:
		log.Printf("deals: mutation: %v", err)
		sendDealError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Не удалось выполнить операцию со сделкой")
	}
}
