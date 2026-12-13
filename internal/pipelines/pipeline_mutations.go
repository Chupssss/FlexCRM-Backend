package pipelines

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type PipelineInput struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
}

type Pipeline struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Description *string   `json:"description"`
}

func (s *Service) CreatePipeline(ctx context.Context, companyID uuid.UUID, input PipelineInput) (Pipeline, error) {
	if input.Name == nil || (input.Description != nil && strings.ContainsRune(*input.Description, 0)) {
		return Pipeline{}, errInvalidInput
	}

	name, err := validateName(*input.Name)
	if err != nil {
		return Pipeline{}, err
	}

	return s.repo.createPipeline(ctx, companyID, name, input.Description)
}

func (s *Service) UpdatePipeline(ctx context.Context, companyID, pipelineID uuid.UUID, input PipelineInput) (Pipeline, error) {
	if (input.Name == nil && input.Description == nil) || (input.Description != nil && strings.ContainsRune(*input.Description, 0)) {
		return Pipeline{}, errInvalidInput
	}

	if input.Name != nil {
		name, err := validateName(*input.Name)
		if err != nil {
			return Pipeline{}, err
		}
		input.Name = &name
	}

	return s.repo.updatePipeline(ctx, companyID, pipelineID, input)
}

func (s *Service) DeletePipeline(ctx context.Context, companyID, pipelineID uuid.UUID) error {
	return s.repo.deletePipeline(ctx, companyID, pipelineID)
}

func validateName(value string) (string, error) {
	name := strings.TrimSpace(value)
	if name == "" || strings.ContainsRune(name, 0) || utf8.RuneCountInString(name) > 150 {
		return "", errInvalidInput
	}
	return name, nil
}

func (r *Repository) createPipeline(ctx context.Context, companyID uuid.UUID, name string, description *string) (Pipeline, error) {
	var pipeline Pipeline
	err := r.db.QueryRow(ctx, `
		INSERT INTO pipelines (company_id, name, description, created_at, updated_at)
		VALUES ($1, $2, NULLIF($3::text, ''), now(), now())
		RETURNING id, name, description
	`, companyID, name, description).Scan(&pipeline.ID, &pipeline.Name, &pipeline.Description)
	return pipeline, err
}

func (r *Repository) updatePipeline(ctx context.Context, companyID, pipelineID uuid.UUID, input PipelineInput) (Pipeline, error) {
	var pipeline Pipeline
	err := r.db.QueryRow(ctx, `
		UPDATE pipelines
		SET name = COALESCE($3, name),
		    description = CASE WHEN $4::text IS NULL THEN description ELSE NULLIF($4, '') END,
		    updated_at = clock_timestamp()
		WHERE company_id = $1 AND id = $2
		RETURNING id, name, description
	`, companyID, pipelineID, input.Name, input.Description).Scan(&pipeline.ID, &pipeline.Name, &pipeline.Description)
	if errors.Is(err, pgx.ErrNoRows) {
		return Pipeline{}, errPipelineNotFound
	}
	return pipeline, err
}

func (r *Repository) deletePipeline(ctx context.Context, companyID, pipelineID uuid.UUID) error {
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var lockedID uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT id FROM pipelines WHERE company_id = $1 AND id = $2 FOR UPDATE
		`, companyID, pipelineID).Scan(&lockedID)
		if errors.Is(err, pgx.ErrNoRows) {
			return errPipelineNotFound
		}
		if err != nil {
			return err
		}

		var inUse bool
		err = tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM deals WHERE pipeline_id = $1)
		`, lockedID).Scan(&inUse)
		if err != nil {
			return err
		}
		if inUse {
			return errInUse
		}

		if _, err := tx.Exec(ctx, `DELETE FROM pipeline_stages WHERE pipeline_id = $1`, lockedID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM pipelines WHERE company_id = $1 AND id = $2`, companyID, lockedID)
		return err
	})

	var dbErr *pgconn.PgError
	if errors.As(err, &dbErr) && dbErr.Code == "23503" {
		return errInUse
	}
	return err
}
