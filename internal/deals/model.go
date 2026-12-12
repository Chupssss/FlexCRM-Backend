package deals

import (
	"time"

	"github.com/google/uuid"
)

type BoardResponse struct {
	Pipelines []BoardPipeline `json:"pipelines"`
}

type BoardPipeline struct {
	ID        uuid.UUID    `json:"id"`
	Name      string       `json:"name"`
	DealCount int64        `json:"deal_count"`
	Stages    []BoardStage `json:"stages"`
}

type BoardStage struct {
	ID        uuid.UUID   `json:"id"`
	Name      string      `json:"name"`
	Position  int         `json:"position"`
	DealCount int64       `json:"deal_count"`
	Deals     []BoardDeal `json:"deals"`
}

type BoardDeal struct {
	ID                  uuid.UUID   `json:"id"`
	Title               string      `json:"title"`
	Description         *string     `json:"description"`
	Amount              *float64    `json:"amount"`
	Currency            string      `json:"currency"`
	ExpectedCloseAt     *time.Time  `json:"expected_close_at"`
	ResponsibleUserName *string     `json:"responsible_user_name"`
	Client              BoardClient `json:"client"`
}

type BoardClient struct {
	ID          uuid.UUID `json:"id"`
	ClientType  string    `json:"client_type"`
	FirstName   *string   `json:"first_name"`
	LastName    *string   `json:"last_name"`
	CompanyName *string   `json:"company_name"`
}
type CreateDealRequest struct {
	Title             string     `json:"title"`
	Description       *string    `json:"description"`
	Amount            *float64   `json:"amount"`
	Currency          string     `json:"currency"`
	ExpectedCloseAt   *time.Time `json:"expected_close_at"`
	PipelineID        uuid.UUID  `json:"pipeline_id"`
	StageID           uuid.UUID  `json:"stage_id"`
	ClientID          uuid.UUID  `json:"client_id"`
	ResponsibleUserID uuid.UUID  `json:"responsible_user_id"`
}

type CreateDealResponse struct {
	ID                uuid.UUID  `json:"id"`
	Title             string     `json:"title"`
	Description       *string    `json:"description"`
	Amount            float64    `json:"amount"`
	Currency          string     `json:"currency"`
	ExpectedCloseAt   *time.Time `json:"expected_close_at"`
	ClientID          uuid.UUID  `json:"client_id"`
	ResponsibleUserID uuid.UUID  `json:"responsible_user_id"`
	PipelineID        uuid.UUID  `json:"pipeline_id"`
	StageID           uuid.UUID  `json:"stage_id"`
	CreatedAt         time.Time  `json:"created_at"`
}
