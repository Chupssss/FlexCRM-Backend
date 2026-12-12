package clients

import (
	"context"
	"github.com/google/uuid"
)

func (r *Repository) GetContacts(ctx context.Context, companyID, id uuid.UUID) ([]Contact, error) {
	var exists bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM clients WHERE company_id=$1 AND id=$2)`, companyID, id).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := r.db.Query(ctx, `SELECT id,first_name,last_name,position,email,phone,is_primary FROM contacts WHERE client_id=$1 ORDER BY is_primary DESC,created_at,id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	contacts := make([]Contact, 0)
	for rows.Next() {
		var c Contact
		if err = rows.Scan(&c.ID, &c.FirstName, &c.LastName, &c.Position, &c.Email, &c.Phone, &c.IsPrimary); err != nil {
			return nil, err
		}
		contacts = append(contacts, c)
	}
	return contacts, rows.Err()
}

func (r *Repository) SaveContact(ctx context.Context, companyID, clientID, id uuid.UUID, input ContactInput) (*Contact, error) {
	tx, kind, err := r.clientTransaction(ctx, companyID, clientID)
	if err != nil {
		return nil, err
	}
	defer rollback(tx)
	if kind != "COMPANY" || (input.IsPrimary && input.LastName == nil) {
		return nil, ErrInvalid
	}
	if id != uuid.Nil {
		var exists bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM contacts WHERE id=$1 AND client_id=$2)`, id, clientID).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			return nil, ErrNotFound
		}
	}
	if input.IsPrimary {
		if _, err = tx.Exec(ctx, `UPDATE contacts SET is_primary=FALSE,updated_at=NOW() WHERE client_id=$1 AND is_primary=TRUE`, clientID); err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `UPDATE clients SET first_name=$2,last_name=$3,updated_at=NOW() WHERE id=$1`, clientID, input.FirstName, input.LastName); err != nil {
			return nil, err
		}
	}
	if id == uuid.Nil {
		id = uuid.New()
		_, err = tx.Exec(ctx, `INSERT INTO contacts (id,client_id,first_name,last_name,position,email,phone,is_primary,created_at,updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,NOW(),NOW())`, id, clientID, input.FirstName, input.LastName, input.Position, input.Email, input.Phone, input.IsPrimary)
	} else {
		_, err = tx.Exec(ctx, `UPDATE contacts SET first_name=$3,last_name=$4,position=$5,email=$6,phone=$7,is_primary=$8,updated_at=NOW() WHERE id=$1 AND client_id=$2`, id, clientID, input.FirstName, input.LastName, input.Position, input.Email, input.Phone, input.IsPrimary)
	}
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &Contact{
		ID:        id,
		FirstName: input.FirstName,
		LastName:  input.LastName,
		Position:  input.Position,
		Email:     input.Email,
		Phone:     input.Phone,
		IsPrimary: input.IsPrimary,
	}, nil
}

func (r *Repository) DeleteContact(ctx context.Context, companyID, clientID, id uuid.UUID) error {
	tx, _, err := r.clientTransaction(ctx, companyID, clientID)
	if err != nil {
		return err
	}
	defer rollback(tx)
	result, err := tx.Exec(ctx, `DELETE FROM contacts WHERE id=$1 AND client_id=$2`, id, clientID)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}
