package clients

import (
	"context"
	"github.com/google/uuid"
)

func (r *Repository) GetUsers(ctx context.Context, companyID uuid.UUID) ([]User, error) {
	rows, err := r.db.Query(ctx, `SELECT id,first_name,last_name FROM users WHERE company_id=$1 AND is_active=TRUE ORDER BY first_name,last_name,id`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := make([]User, 0)
	for rows.Next() {
		var u User
		if err = rows.Scan(&u.ID, &u.FirstName, &u.LastName); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}
