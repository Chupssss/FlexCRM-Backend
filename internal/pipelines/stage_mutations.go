package pipelines

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type StageInput struct {
	Name      *string `json:"name"`
	Position  *int    `json:"position"`
	StageType *string `json:"stage_type"`
}

func (input StageInput) validated() (StageInput, error) {
	if input.Name != nil {
		name, err := validateName(*input.Name)
		if err != nil {
			return StageInput{}, err
		}
		input.Name = &name
	}
	if input.Position != nil && *input.Position < 0 {
		return StageInput{}, errInvalidInput
	}
	if input.StageType != nil {
		switch *input.StageType {
		case "OPEN", "WON", "LOST":
		default:
			return StageInput{}, errInvalidInput
		}
	}
	return input, nil
}

func (s *Service) CreateStage(ctx context.Context, companyID, pipelineID uuid.UUID, input StageInput) (Stage, error) {
	input, err := input.validated()
	if err != nil || input.Name == nil {
		return Stage{}, errInvalidInput
	}

	stage := Stage{ID: uuid.New(), PipelineID: pipelineID, Name: *input.Name, StageType: "OPEN"}
	if input.StageType != nil {
		stage.StageType = *input.StageType
	}
	err = pgx.BeginFunc(ctx, s.repo.db, func(tx pgx.Tx) error {
		order, err := lockStageOrder(ctx, tx, companyID, pipelineID)
		if err != nil {
			return err
		}
		stage.Position = len(order)
		if input.Position != nil {
			stage.Position = *input.Position
		}
		if stage.Position > len(order) {
			return errInvalidInput
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO pipeline_stages (id, pipeline_id, name, position, stage_type, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
		`, stage.ID, pipelineID, stage.Name, stage.Position, stage.StageType); err != nil {
			return err
		}
		return saveStageOrder(ctx, tx, pipelineID, slices.Insert(order, stage.Position, stage.ID))
	})
	if err != nil {
		return Stage{}, err
	}
	return stage, nil
}

func (s *Service) UpdateStage(ctx context.Context, companyID, pipelineID, stageID uuid.UUID, input StageInput) (Stage, error) {
	input, err := input.validated()
	if err != nil || (input.Name == nil && input.Position == nil && input.StageType == nil) {
		return Stage{}, errInvalidInput
	}

	var stage Stage
	err = pgx.BeginFunc(ctx, s.repo.db, func(tx pgx.Tx) error {
		order, err := lockStageOrder(ctx, tx, companyID, pipelineID)
		if err != nil {
			return err
		}
		index := slices.Index(order, stageID)
		if index < 0 {
			return errStageNotFound
		}
		position := index
		if input.Position != nil {
			position = *input.Position
		}
		if position >= len(order) {
			return errInvalidInput
		}

		err = tx.QueryRow(ctx, `
			UPDATE pipeline_stages
			SET name = COALESCE($3, name), stage_type = COALESCE($4, stage_type),
			    position = $5, updated_at = NOW()
			WHERE pipeline_id = $1 AND id = $2
			RETURNING id, pipeline_id, name, position, stage_type
		`, pipelineID, stageID, input.Name, input.StageType, position).
			Scan(&stage.ID, &stage.PipelineID, &stage.Name, &stage.Position, &stage.StageType)
		if err != nil {
			return err
		}
		if index != position {
			order = slices.Delete(order, index, index+1)
			order = slices.Insert(order, position, stageID)
		}
		return saveStageOrder(ctx, tx, pipelineID, order)
	})
	if err != nil {
		return Stage{}, err
	}
	return stage, nil
}

func (s *Service) DeleteStage(ctx context.Context, companyID, pipelineID, stageID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.repo.db, func(tx pgx.Tx) error {
		order, err := lockStageOrder(ctx, tx, companyID, pipelineID)
		if err != nil {
			return err
		}
		index := slices.Index(order, stageID)
		if index < 0 {
			return errStageNotFound
		}
		var inUse bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deals WHERE stage_id = $1)`, stageID).Scan(&inUse); err != nil {
			return err
		}
		if inUse {
			return errInUse
		}

		if _, err := tx.Exec(ctx, `DELETE FROM pipeline_stages WHERE pipeline_id = $1 AND id = $2`, pipelineID, stageID); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23503" {
				return errInUse
			}
			return err
		}
		return saveStageOrder(ctx, tx, pipelineID, slices.Delete(order, index, index+1))
	})
}

func lockStageOrder(ctx context.Context, tx pgx.Tx, companyID, pipelineID uuid.UUID) ([]uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT id FROM pipelines WHERE id = $1 AND company_id = $2 FOR UPDATE
	`, pipelineID, companyID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errPipelineNotFound
	}
	if err != nil {
		return nil, err
	}

	rows, err := tx.Query(ctx, `
		SELECT id FROM pipeline_stages WHERE pipeline_id = $1 ORDER BY position, id
	`, pipelineID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

func saveStageOrder(ctx context.Context, tx pgx.Tx, pipelineID uuid.UUID, order []uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		UPDATE pipeline_stages AS stage
		SET position = desired.ordinality - 1, updated_at = NOW()
		FROM unnest($2::uuid[]) WITH ORDINALITY AS desired(id, ordinality)
		WHERE stage.pipeline_id = $1 AND stage.id = desired.id
		  AND stage.position <> desired.ordinality - 1
	`, pipelineID, order)
	return err
}
