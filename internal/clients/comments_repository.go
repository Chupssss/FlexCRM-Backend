package clients

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (r *Repository) GetComments(ctx context.Context, companyID, id uuid.UUID) ([]Comment, error) {
	var exists bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM clients WHERE company_id=$1 AND id=$2)`, companyID, id).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := r.db.Query(ctx, `SELECT cm.id,cm.author_id,cm.text,concat_ws(' ',u.first_name,u.last_name),cm.created_at,cm.updated_at FROM comments cm JOIN users u ON u.id=cm.author_id AND u.company_id=cm.company_id WHERE cm.company_id=$1 AND cm.client_id=$2 ORDER BY cm.created_at DESC,cm.id DESC`, companyID, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	comments := make([]Comment, 0)
	for rows.Next() {
		var c Comment
		if err = rows.Scan(&c.ID, &c.AuthorID, &c.Text, &c.AuthorName, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		comments = append(comments, c)
	}
	return comments, rows.Err()
}

func (r *Repository) SaveComment(ctx context.Context, companyID, authorID, clientID, id uuid.UUID, text string) (*Comment, error) {
	tx, _, err := r.clientTransaction(ctx, companyID, clientID)
	if err != nil {
		return nil, err
	}
	defer rollback(tx)
	var c Comment
	if id == uuid.Nil {
		var author uuid.UUID
		err = tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1 AND company_id=$2 AND is_active=TRUE FOR KEY SHARE", authorID, companyID).Scan(&author)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInvalid
		}
		if err != nil {
			return nil, err
		}
		id = uuid.New()
		_, err = tx.Exec(ctx, `INSERT INTO comments (id,company_id,author_id,client_id,text,created_at,updated_at) VALUES ($1,$2,$3,$4,$5,NOW(),NOW())`, id, companyID, author, clientID, text)
		if err != nil {
			return nil, err
		}
	} else {
		result, err := tx.Exec(ctx, `UPDATE comments SET text=$4,updated_at=NOW() WHERE id=$1 AND company_id=$2 AND client_id=$3`, id, companyID, clientID, text)
		if err != nil {
			return nil, err
		}
		if result.RowsAffected() == 0 {
			return nil, ErrNotFound
		}
	}
	err = tx.QueryRow(ctx, `SELECT cm.id,cm.author_id,cm.text,concat_ws(' ',u.first_name,u.last_name),cm.created_at,cm.updated_at FROM comments cm JOIN users u ON u.id=cm.author_id WHERE cm.id=$1`, id).Scan(&c.ID, &c.AuthorID, &c.Text, &c.AuthorName, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *Repository) DeleteComment(ctx context.Context, companyID, clientID, id uuid.UUID) error {
	tx, _, err := r.clientTransaction(ctx, companyID, clientID)
	if err != nil {
		return err
	}
	defer rollback(tx)
	result, err := tx.Exec(ctx, `DELETE FROM comments WHERE id=$1 AND company_id=$2 AND client_id=$3`, id, companyID, clientID)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}
