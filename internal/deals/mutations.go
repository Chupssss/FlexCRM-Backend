package deals

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Поле PATCH может отсутствовать или быть явно передано со значением null.
type patchField[T any] struct {
	Set   bool
	Value *T
}

func (f *patchField[T]) UnmarshalJSON(data []byte) error {
	f.Set = true
	return json.Unmarshal(data, &f.Value)
}

type UpdateRequest struct {
	Title             patchField[string]    `json:"title"`
	Description       patchField[string]    `json:"description"`
	Amount            patchField[float64]   `json:"amount"`
	Currency          patchField[string]    `json:"currency"`
	ExpectedCloseAt   patchField[time.Time] `json:"expected_close_at"`
	ClientID          patchField[uuid.UUID] `json:"client_id"`
	ResponsibleUserID patchField[uuid.UUID] `json:"responsible_user_id"`
}

type MoveStageRequest struct {
	StageID uuid.UUID `json:"stage_id"`
}

type MutationResponse struct {
	ID                uuid.UUID  `json:"id"`
	Title             string     `json:"title"`
	Description       *string    `json:"description"`
	Amount            *float64   `json:"amount"`
	Currency          string     `json:"currency"`
	ExpectedCloseAt   *time.Time `json:"expected_close_at"`
	ClientID          uuid.UUID  `json:"client_id"`
	ResponsibleUserID *uuid.UUID `json:"responsible_user_id"`
	PipelineID        uuid.UUID  `json:"pipeline_id"`
	StageID           uuid.UUID  `json:"stage_id"`
	UpdatedAt         time.Time  `json:"updated_at"`
}
