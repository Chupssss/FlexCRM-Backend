package pipelines

import "github.com/google/uuid"

type PipelineOption struct {
	Description *string   `json:"description"`
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
}

type Stage struct {
	ID         uuid.UUID `json:"id"`
	PipelineID uuid.UUID `json:"pipeline_id"`
	Name       string    `json:"name"`
	Position   int       `json:"position"`
	StageType  string    `json:"stage_type"`
}
