package deals

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

func (r *PostgresRepository) Create(
	ctx context.Context,
	companyID, createdBy uuid.UUID,
	input CreateDealRequest,
) (*CreateDealResponse, error) {
	var result CreateDealResponse
	err := r.db.QueryRow(ctx, `
		INSERT INTO deals (
			company_id, created_by, title, description, amount, currency,
			expected_close_at, client_id, responsible_user_id,
			pipeline_id, stage_id, created_at, updated_at
		)
		SELECT
			p.company_id, $2, $3, $4, $5, $6,
			$7, c.id, u.id,
			p.id, s.id, statement_timestamp(), statement_timestamp()
		FROM pipeline_stages AS s
		JOIN pipelines AS p ON p.id = s.pipeline_id
		JOIN clients AS c ON c.id = $8 AND c.company_id = p.company_id
		JOIN users AS u ON u.id = $9 AND u.company_id = p.company_id AND u.is_active
		WHERE s.id = $10 AND p.id = $11 AND p.company_id = $1
		FOR SHARE OF u
		RETURNING id, title, description, amount, currency, expected_close_at,
		          client_id, responsible_user_id, pipeline_id, stage_id, created_at
	`,
		companyID, createdBy, input.Title, input.Description, input.Amount,
		input.Currency, input.ExpectedCloseAt, input.ClientID,
		input.ResponsibleUserID, input.StageID, input.PipelineID,
	).Scan(
		&result.ID, &result.Title, &result.Description, &result.Amount,
		&result.Currency, &result.ExpectedCloseAt, &result.ClientID,
		&result.ResponsibleUserID, &result.PipelineID, &result.StageID,
		&result.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errRelatedNotFound
	}
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (r *PostgresRepository) Update(ctx context.Context, companyID, id uuid.UUID, input UpdateRequest) (*MutationResponse, error) {
	return r.updateDeal(ctx, companyID, id, `
		UPDATE deals AS d
		SET title = CASE WHEN $3::boolean THEN $4 ELSE d.title END,
		    description = CASE WHEN $5::boolean THEN $6 ELSE d.description END,
		    amount = CASE WHEN $7::boolean THEN $8::numeric ELSE d.amount END,
		    currency = CASE WHEN $9::boolean THEN $10 ELSE d.currency END,
		    expected_close_at = CASE WHEN $11::boolean THEN $12 ELSE d.expected_close_at END,
		    client_id = CASE WHEN $13::boolean THEN $14 ELSE d.client_id END,
		    responsible_user_id = CASE WHEN $15::boolean THEN $16 ELSE d.responsible_user_id END,
		    updated_at = clock_timestamp()
		WHERE d.company_id = $1 AND d.id = $2
		  AND (NOT $13 OR EXISTS (SELECT 1 FROM clients WHERE company_id = d.company_id AND id = $14))
		  AND (NOT $15 OR $16::uuid IS NULL OR EXISTS (
		      SELECT 1 FROM users AS u
		      WHERE u.company_id = d.company_id AND u.id = $16 AND u.is_active
		      FOR SHARE OF u
		  ))
	`,
		input.Title.Set, input.Title.Value, input.Description.Set, input.Description.Value,
		input.Amount.Set, input.Amount.Value, input.Currency.Set, input.Currency.Value,
		input.ExpectedCloseAt.Set, input.ExpectedCloseAt.Value, input.ClientID.Set, input.ClientID.Value,
		input.ResponsibleUserID.Set, input.ResponsibleUserID.Value,
	)
}

func (r *PostgresRepository) MoveStage(ctx context.Context, companyID, id, stageID uuid.UUID) (*MutationResponse, error) {
	return r.updateDeal(ctx, companyID, id, `
		UPDATE deals AS d
		SET stage_id = $3, updated_at = clock_timestamp()
		WHERE d.company_id = $1 AND d.id = $2
		  AND EXISTS (
		      SELECT 1 FROM pipeline_stages AS s
		      JOIN pipelines AS p ON p.id = s.pipeline_id
		      WHERE s.id = $3 AND s.pipeline_id = d.pipeline_id AND p.company_id = d.company_id
		  )
	`, stageID)
}

func (r *PostgresRepository) updateDeal(ctx context.Context, companyID, id uuid.UUID, query string, args ...any) (*MutationResponse, error) {
	var result MutationResponse
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		// Блокировка отделяет отсутствие сделки от неверной связанной записи
		// и не даёт параллельному удалению вмешаться между проверкой и обновлением.
		var lockedID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id FROM deals WHERE company_id = $1 AND id = $2 FOR UPDATE`, companyID, id).Scan(&lockedID)
		if errors.Is(err, pgx.ErrNoRows) {
			return errDealNotFound
		}
		if err != nil {
			return err
		}

		params := append([]any{companyID, id}, args...)
		err = tx.QueryRow(ctx, query+`
			RETURNING id, title, description, amount, currency, expected_close_at,
			          client_id, responsible_user_id, pipeline_id, stage_id, updated_at
		`, params...).Scan(
			&result.ID, &result.Title, &result.Description, &result.Amount, &result.Currency, &result.ExpectedCloseAt,
			&result.ClientID, &result.ResponsibleUserID, &result.PipelineID, &result.StageID, &result.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return errRelatedNotFound
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (r *PostgresRepository) Delete(ctx context.Context, companyID, id uuid.UUID) error {
	var deleted bool
	err := r.db.QueryRow(ctx, `
		WITH deleted AS (
		    DELETE FROM deals WHERE company_id = $1 AND id = $2 RETURNING id, company_id
		), removed_comments AS (
		    DELETE FROM comments AS c USING deleted AS d
		    WHERE c.deal_id = d.id AND c.company_id = d.company_id
		)
		SELECT EXISTS (SELECT 1 FROM deleted)
	`, companyID, id).Scan(&deleted)
	var dbErr *pgconn.PgError
	if errors.As(err, &dbErr) && dbErr.ConstraintName == "tasks_deal_id_fkey" {
		return errLinkedTasks
	}
	if err != nil {
		return err
	}
	if !deleted {
		return errDealNotFound
	}
	return nil
}
