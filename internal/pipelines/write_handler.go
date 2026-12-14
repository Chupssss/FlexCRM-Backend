package pipelines

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"

	"FlexCRM-Backend/internal/customerror"
	"FlexCRM-Backend/internal/middleware"
	"github.com/google/uuid"
)

var (
	errInvalidInput  = errors.New("invalid pipeline or stage input")
	errStageNotFound = errors.New("stage not found")
	errInUse         = errors.New("pipeline or stage has deals")
)

func writeError(w http.ResponseWriter, err error) {
	if customerror.SendSubscriptionError(w, err, true) {
		return
	}
	problem := customerror.AppError{HTTPStatus: 500, Code: "INTERNAL_ERROR", Message: "Не удалось сохранить изменения"}
	switch {
	case errors.Is(err, errInvalidInput):
		problem = customerror.AppError{HTTPStatus: 400, Code: "VALIDATION_ERROR", Message: "Проверьте параметры воронки или стадии"}
	case errors.Is(err, errPipelineNotFound):
		problem = customerror.AppError{HTTPStatus: 404, Code: "PIPELINE_NOT_FOUND", Message: "Воронка не найдена"}
	case errors.Is(err, errStageNotFound):
		problem = customerror.AppError{HTTPStatus: 404, Code: "STAGE_NOT_FOUND", Message: "Стадия не найдена"}
	case errors.Is(err, errInUse):
		problem = customerror.AppError{HTTPStatus: 409, Code: "LINKED_DEALS", Message: "Перед удалением перенесите или удалите связанные сделки"}
	default:
		log.Printf("pipelines: %v", err)
	}
	customerror.SendError(w, &problem)
}

func adminCompany(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	u, ok := middleware.UserFromContext(r.Context())
	if !ok {
		customerror.SendError(w, &customerror.AppError{HTTPStatus: 401, Code: "UNAUTHORIZED", Message: "Требуется авторизация"})
		return uuid.Nil, false
	}
	if u.Role != "ADMIN" {
		customerror.SendError(w, &customerror.AppError{HTTPStatus: 403, Code: "FORBIDDEN", Message: "Изменять воронки и стадии может только администратор"})
		return uuid.Nil, false
	}
	return u.Company_id, true
}

func decodeInput(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}

func respond(w http.ResponseWriter, r *http.Request, result any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodPost {
		w.WriteHeader(http.StatusCreated)
	}
	if err := json.NewEncoder(w).Encode(result); err != nil {
		log.Printf("pipeline response: %v", err)
	}
}

func (h *Handler) WritePipeline(w http.ResponseWriter, r *http.Request) {
	company, ok := adminCompany(w, r)
	if !ok {
		return
	}
	var in PipelineInput
	if r.Method != http.MethodDelete && !decodeInput(w, r, &in) {
		writeError(w, errInvalidInput)
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodPost {
		result, err := h.service.CreatePipeline(ctx, company, in)
		respond(w, r, result, err)
		return
	}
	id, err := uuid.Parse(r.PathValue("pipeline_id"))
	if err != nil || id == uuid.Nil {
		writeError(w, errInvalidInput)
		return
	}
	if r.Method == http.MethodDelete {
		respond(w, r, nil, h.service.DeletePipeline(ctx, company, id))
		return
	}
	result, err := h.service.UpdatePipeline(ctx, company, id, in)
	respond(w, r, result, err)
}

func (h *Handler) WriteStage(w http.ResponseWriter, r *http.Request) {
	company, ok := adminCompany(w, r)
	if !ok {
		return
	}
	pipeline, err := uuid.Parse(r.PathValue("pipeline_id"))
	if err != nil || pipeline == uuid.Nil {
		writeError(w, errInvalidInput)
		return
	}
	var in StageInput
	if r.Method != http.MethodDelete && !decodeInput(w, r, &in) {
		writeError(w, errInvalidInput)
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodPost {
		result, err := h.service.CreateStage(ctx, company, pipeline, in)
		respond(w, r, result, err)
		return
	}
	id, err := uuid.Parse(r.PathValue("stage_id"))
	if err != nil || id == uuid.Nil {
		writeError(w, errInvalidInput)
		return
	}
	if r.Method == http.MethodDelete {
		respond(w, r, nil, h.service.DeleteStage(ctx, company, pipeline, id))
		return
	}
	result, err := h.service.UpdateStage(ctx, company, pipeline, id, in)
	respond(w, r, result, err)
}
