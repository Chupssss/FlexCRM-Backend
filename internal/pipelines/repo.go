package pipelines

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

var errPipelineNotFound = errors.New("pipeline not found")

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

func (r *Repository) Get_Option(ctx context.Context, companyID uuid.UUID) ([]PipelineOption, error) {
	rows, err := r.db.Query(ctx,
		`
		select id, name, description from pipelines
		where company_id = $1
		and is_active = true
		order by name
		`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	options := make([]PipelineOption, 0)
	for rows.Next() {
		var option PipelineOption
		if err := rows.Scan(
			&option.ID,
			&option.Name,
			&option.Description,
		); err != nil {
			return nil, err
		}
		options = append(options, option)
	}
	return options, rows.Err()
}

func (r *Repository) Get_Stages(ctx context.Context, companyID uuid.UUID, id uuid.UUID) ([]Stage, error) {
	rows, err := r.db.Query(ctx,
		`
	SELECT ps.id, p.id, COALESCE(ps.name, ''), COALESCE(ps.position, 0), COALESCE(ps.stage_type, '')
	FROM pipelines p
	LEFT JOIN pipeline_stages ps ON ps.pipeline_id = p.id
	WHERE p.id = $1
	AND p.company_id = $2
	ORDER BY ps.position ASC, ps.id;
	`, id, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stages := make([]Stage, 0)
	found := false
	for rows.Next() {
		found = true
		var stage Stage
		var stageID *uuid.UUID
		err := rows.Scan(
			&stageID,
			&stage.PipelineID,
			&stage.Name,
			&stage.Position,
			&stage.StageType,
		)
		if err != nil {
			return nil, err
		}
		if stageID != nil {
			stage.ID = *stageID
			stages = append(stages, stage)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !found {
		return nil, errPipelineNotFound
	}
	return stages, nil
}
