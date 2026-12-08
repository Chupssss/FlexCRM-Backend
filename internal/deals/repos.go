package deals

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresRepository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *PostgresRepository {
	return &PostgresRepository{db: db}
}

func (r *PostgresRepository) GetBoard(ctx context.Context, companyID uuid.UUID) (*BoardResponse, error) {
	// Соединяем сделку с клиентом до LEFT JOIN, чтобы чужой клиент не попал в ответ,
	// а стадия без доступных сделок всё равно сохранилась.
	rows, err := r.db.Query(ctx, `
		SELECT p.id, p.name,
		       s.id, COALESCE(s.name, ''), COALESCE(s.position, 0),
		       d.id, COALESCE(d.title, ''), d.description, d.amount,
		       COALESCE(d.currency::text, ''), d.expected_close_at,
		       NULLIF(trim(concat_ws(' ', u.first_name, u.last_name)), ''),
		       c.id, COALESCE(c.client_type, ''), c.first_name, c.last_name, c.company_name
		FROM pipelines p
		LEFT JOIN pipeline_stages s ON s.pipeline_id = p.id
		LEFT JOIN (deals d JOIN clients c ON c.id = d.client_id AND c.company_id = d.company_id)
		       ON d.stage_id = s.id AND d.pipeline_id = p.id AND d.company_id = p.company_id
		LEFT JOIN users u ON u.id = d.responsible_user_id AND u.company_id = p.company_id
		WHERE p.company_id = $1 AND p.is_active
		ORDER BY p.name, p.id, s.position, s.id, d.created_at DESC, d.id
	`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := &BoardResponse{Pipelines: make([]BoardPipeline, 0)}
	var pipeline *BoardPipeline
	var stage *BoardStage
	for rows.Next() {
		var pipelineID uuid.UUID
		var stageID, dealID, clientID *uuid.UUID
		var pipelineName string
		var stageData BoardStage
		var deal BoardDeal
		if err := rows.Scan(
			&pipelineID, &pipelineName,
			&stageID, &stageData.Name, &stageData.Position,
			&dealID, &deal.Title, &deal.Description, &deal.Amount, &deal.Currency,
			&deal.ExpectedCloseAt, &deal.ResponsibleUserName,
			&clientID, &deal.Client.ClientType, &deal.Client.FirstName,
			&deal.Client.LastName, &deal.Client.CompanyName,
		); err != nil {
			return nil, err
		}

		// ORDER BY собирает строки одной воронки и стадии подряд.
		if pipeline == nil || pipeline.ID != pipelineID {
			result.Pipelines = append(result.Pipelines, BoardPipeline{
				ID: pipelineID, Name: pipelineName, Stages: make([]BoardStage, 0),
			})
			pipeline = &result.Pipelines[len(result.Pipelines)-1]
			stage = nil
		}
		if stageID == nil {
			continue
		}
		if stage == nil || stage.ID != *stageID {
			stageData.ID = *stageID
			stageData.Deals = make([]BoardDeal, 0)
			pipeline.Stages = append(pipeline.Stages, stageData)
			stage = &pipeline.Stages[len(pipeline.Stages)-1]
		}
		if dealID == nil {
			continue
		}
		deal.ID = *dealID
		deal.Client.ID = *clientID
		stage.Deals = append(stage.Deals, deal)
		stage.DealCount++
		pipeline.DealCount++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}
