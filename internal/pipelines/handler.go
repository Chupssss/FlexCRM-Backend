package pipelines

import (
	"encoding/json"
	"errors"
	"net/http"

	"FlexCRM-Backend/internal/customerror"
	"FlexCRM-Backend/internal/middleware"

	"github.com/google/uuid"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{
		service: service,
	}
}

func (h *Handler) Get_Option(w http.ResponseWriter, r *http.Request) {
	companyID, ok := middleware.CompanyIDFromContext(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	options, err := h.service.Get_Option(r.Context(), companyID)
	if err != nil {
		customerror.SendError(w, &customerror.AppError{HTTPStatus: http.StatusInternalServerError, Code: "INTERNAL_ERROR", Message: "Failed to get pipelines"})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(options)
}

func (h *Handler) Get_Stages(w http.ResponseWriter, r *http.Request) {
	pipelineID, err := uuid.Parse(r.PathValue("pipeline_id"))
	if err != nil {
		customerror.SendError(w, &customerror.AppError{HTTPStatus: http.StatusBadRequest, Code: "INVALID_PIPELINE_ID", Message: "Invalid pipeline ID"})
		return
	}
	companyID, ok := middleware.CompanyIDFromContext(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	stages, err := h.service.Get_Stages(r.Context(), companyID, pipelineID)
	if errors.Is(err, errPipelineNotFound) {
		customerror.SendError(w, &customerror.AppError{HTTPStatus: http.StatusNotFound, Code: "PIPELINE_NOT_FOUND", Message: "Pipeline not found"})
		return
	}
	if err != nil {
		customerror.SendError(w, &customerror.AppError{HTTPStatus: http.StatusInternalServerError, Code: "INTERNAL_ERROR", Message: "Failed to get pipeline stages"})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(stages)
}
