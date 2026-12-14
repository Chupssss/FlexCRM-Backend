package clients

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (r *Repository) GetTags(ctx context.Context, companyID uuid.UUID) ([]Tag, error) {
	rows, err := r.db.Query(ctx, `SELECT id,name FROM tags WHERE company_id=$1 ORDER BY name,id`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tags := make([]Tag, 0)
	for rows.Next() {
		var t Tag
		if err = rows.Scan(&t.ID, &t.Name); err != nil {
			return nil, err
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}

func (r *Repository) CreateTag(ctx context.Context, companyID uuid.UUID, name string) (*Tag, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer rollback(tx)
	var company uuid.UUID
	if err = tx.QueryRow(ctx, `SELECT id FROM companies WHERE id=$1 FOR UPDATE`, companyID).Scan(&company); err != nil {
		return nil, err
	}
	var t Tag
	err = tx.QueryRow(ctx, `SELECT id,name FROM tags WHERE company_id=$1 AND lower(name)=lower($2) ORDER BY created_at,id LIMIT 1`, companyID, name).Scan(&t.ID, &t.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		t = Tag{ID: uuid.New(), Name: name}
		_, err = tx.Exec(ctx, `INSERT INTO tags (id,company_id,name,created_at) VALUES ($1,$2,$3,NOW())`, t.ID, companyID, name)
	}
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &t, nil
}

func (r *Repository) SetTags(ctx context.Context, companyID, id uuid.UUID, tags []uuid.UUID) error {
	tx, _, err := r.clientTransaction(ctx, companyID, id)
	if err != nil {
		return err
	}
	defer rollback(tx)
	for _, tag := range tags {
		var exists bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tags WHERE id=$1 AND company_id=$2)`, tag, companyID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrInvalid
		}
	}
	if _, err = tx.Exec(ctx, `DELETE FROM client_tags WHERE client_id=$1`, id); err != nil {
		return err
	}
	for _, tag := range tags {
		if _, err = tx.Exec(ctx, `INSERT INTO client_tags (client_id,tag_id) VALUES ($1,$2)`, id, tag); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (r *Repository) GetClientTags(ctx context.Context, companyID, id uuid.UUID) ([]Tag, error) {
	var exists bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM clients WHERE company_id=$1 AND id=$2)`, companyID, id).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := r.db.Query(ctx, `SELECT DISTINCT t.id,t.name FROM tags t JOIN client_tags ct ON ct.tag_id=t.id WHERE ct.client_id=$1 AND t.company_id=$2 ORDER BY t.name,t.id`, id, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tags := make([]Tag, 0)
	for rows.Next() {
		var t Tag
		if err = rows.Scan(&t.ID, &t.Name); err != nil {
			return nil, err
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}
