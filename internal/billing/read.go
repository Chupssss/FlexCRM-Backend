package billing

import (
	"context"
	"encoding/base64"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type planCost struct {
	Base     int64 `json:"base"`
	User     int64 `json:"extra_user"`
	Clients  int64 `json:"extra_1000_clients"`
	Pipeline int64 `json:"extra_pipeline"`
}

type planResponse struct {
	ID      uuid.UUID        `json:"id"`
	Code    string           `json:"code"`
	Limits  map[string]int64 `json:"limits"`
	Monthly planCost         `json:"monthly"`
	Yearly  planCost         `json:"yearly"`
}

func plans(ctx context.Context, db database) (any, error) {
	rows, err := db.Query(ctx, `
        SELECT id,code,users_limit,clients_limit,pipelines_limit,
               monthly,extra_user,extra_1000_clients,extra_pipeline,
               monthly*10,extra_user*10,extra_1000_clients*10,extra_pipeline*10
        FROM billing_plans ORDER BY monthly,code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]planResponse, 0, 3)
	for rows.Next() {
		var p planResponse
		var users, clients, pipelines int64
		m, y := &p.Monthly, &p.Yearly
		if err := rows.Scan(&p.ID, &p.Code, &users, &clients, &pipelines,
			&m.Base, &m.User, &m.Clients, &m.Pipeline, &y.Base, &y.User, &y.Clients, &y.Pipeline); err != nil {
			return nil, err
		}
		p.Limits = map[string]int64{"users": users, "clients": clients, "pipelines": pipelines}
		result = append(result, p)
	}
	return result, rows.Err()
}

type periodResponse struct {
	PlanID     uuid.UUID `json:"plan_id"`
	Plan       string    `json:"plan"`
	Cycle      string    `json:"cycle"`
	Packages   packages  `json:"packages"`
	CycleStart time.Time `json:"cycle_start"`
	StartsAt   time.Time `json:"starts_at"`
	EndsAt     time.Time `json:"ends_at"`
}

type resourceUsage struct {
	Base       int64 `json:"base_limit"`
	Additional int64 `json:"additional"`
	Total      int64 `json:"total_limit"`
	Used       int64 `json:"used"`
	Available  int64 `json:"available"`
	Over       int64 `json:"over_limit"`
}

func usage(base, additional, used int64) resourceUsage {
	return resourceUsage{base, additional, base + additional, used, max(0, base+additional-used), max(0, used-base-additional)}
}

type subscriptionResponse struct {
	Access struct {
		Status    string `json:"status"`
		CanManage bool   `json:"can_manage"`
	} `json:"access"`
	TrialUsed   bool                     `json:"trial_used"`
	AutoRenew   bool                     `json:"auto_renew"`
	Current     *periodResponse          `json:"current_or_last,omitempty"`
	Prepaid     *periodResponse          `json:"prepaid,omitempty"`
	Scheduled   any                      `json:"scheduled,omitempty"`
	GraceEndsAt *time.Time               `json:"grace_ends_at,omitempty"`
	DeleteAfter *time.Time               `json:"delete_after,omitempty"`
	Usage       map[string]resourceUsage `json:"usage,omitempty"`
	Recurring   *int64                   `json:"recurring,omitempty"`
}

func subscription(ctx context.Context, db database, company uuid.UUID) (any, error) {
	var s subscriptionResponse
	s.Access.CanManage = true // Только ADMIN получает полную информацию о подписке.
	var current, prepaid, scheduled *uuid.UUID
	err := db.QueryRow(ctx, `
        SELECT a.status,s.auto_renew,a.delete_after,a.period_id,
               CASE WHEN a.status='GRACE_PERIOD' THEN a.expires_at END,
               EXISTS(SELECT 1 FROM billing_periods WHERE company_id=$1 AND cycle='TRIAL'),
               (SELECT id FROM billing_periods WHERE company_id=$1 AND starts_at>now() ORDER BY starts_at LIMIT 1),
               (SELECT id FROM billing_orders WHERE company_id=$1 AND state='SCHEDULED')
        FROM billing_access a JOIN billing_subscriptions s USING(company_id)
        WHERE a.company_id=$1`, company).Scan(&s.Access.Status, &s.AutoRenew, &s.DeleteAfter, &current,
		&s.GraceEndsAt, &s.TrialUsed, &prepaid, &scheduled)
	if err != nil {
		return nil, err
	}
	if scheduled != nil {
		s.Scheduled, err = order(ctx, db, company, *scheduled)
		if err != nil {
			return nil, err
		}
	}
	for _, id := range []*uuid.UUID{current, prepaid} {
		if id == nil {
			continue
		}
		var p periodResponse
		var users, clients, pipelines int64
		err = db.QueryRow(ctx, `
            SELECT p.plan_id,l.code,p.cycle,p.cycle_start,p.starts_at,p.ends_at,
                   p.extra_users,p.client_packs,p.extra_pipelines,
                   l.users_limit,l.clients_limit,l.pipelines_limit,o.recurring
            FROM billing_periods p JOIN billing_limits l ON l.period_id=p.id
            LEFT JOIN billing_orders o ON o.id=p.order_id
            WHERE p.company_id=$1 AND p.id=$2`, company, *id).Scan(&p.PlanID, &p.Plan, &p.Cycle, &p.CycleStart, &p.StartsAt, &p.EndsAt,
			&p.Packages.Users, &p.Packages.Clients, &p.Packages.Pipelines, &users, &clients, &pipelines, &s.Recurring)
		if err != nil {
			return nil, err
		}
		if id == prepaid {
			s.Prepaid = &p
			continue
		}
		s.Current = &p
		if s.Access.Status == "EXPIRED" {
			continue
		}
		var u, c, w int64
		err = db.QueryRow(ctx, `
            SELECT (SELECT count(*) FROM users WHERE company_id=$1 AND is_active),
                   (SELECT count(*) FROM clients WHERE company_id=$1)+
                   (SELECT count(*) FROM contacts t JOIN clients c ON c.id=t.client_id WHERE c.company_id=$1),
                   (SELECT count(*) FROM pipelines WHERE company_id=$1)`, company).Scan(&u, &c, &w)
		if err != nil {
			return nil, err
		}
		s.Usage = map[string]resourceUsage{
			"users":     usage(users, p.Packages.Users, u),
			"clients":   usage(clients, 1000*p.Packages.Clients, c),
			"pipelines": usage(pipelines, p.Packages.Pipelines, w),
		}
	}
	return s, nil
}

type paymentResponse struct {
	ID        uuid.UUID  `json:"id"`
	OrderID   uuid.UUID  `json:"order_id"`
	Amount    int64      `json:"amount"`
	State     string     `json:"state"`
	CreatedAt time.Time  `json:"created_at"`
	PaidAt    *time.Time `json:"paid_at,omitempty"`
}

func payments(ctx context.Context, db database, company uuid.UUID, cursor string, limit int) (any, error) {
	var lastTime *time.Time
	var lastID uuid.UUID
	if cursor != "" {
		invalid := failure(400, "VALIDATION_ERROR", "Некорректный курсор")
		data, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || len(data) != len(lastID) {
			return nil, invalid
		}
		copy(lastID[:], data)
		err = db.QueryRow(ctx, "SELECT created_at FROM billing_payments WHERE company_id=$1 AND id=$2", company, lastID).Scan(&lastTime)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, invalid
		}
		if err != nil {
			return nil, err
		}
	}
	if limit < 1 || limit > 100 {
		return nil, failure(400, "VALIDATION_ERROR", "Некорректный размер страницы")
	}
	rows, err := db.Query(ctx, `
        SELECT id,order_id,amount,state,created_at,paid_at FROM billing_payments
        WHERE company_id=$1 AND ($2::timestamptz IS NULL OR created_at<$2 OR (created_at=$2 AND id>$3))
        ORDER BY created_at DESC,id LIMIT $4`, company, lastTime, lastID, limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := struct {
		Items []paymentResponse `json:"items"`
		Next  string            `json:"next_cursor,omitempty"`
	}{Items: make([]paymentResponse, 0, limit)}
	for rows.Next() {
		var item paymentResponse
		if err := rows.Scan(&item.ID, &item.OrderID, &item.Amount, &item.State, &item.CreatedAt, &item.PaidAt); err != nil {
			return nil, err
		}
		if len(result.Items) == limit {
			result.Next = base64.RawURLEncoding.EncodeToString(result.Items[limit-1].ID[:])
			continue
		}
		result.Items = append(result.Items, item)
	}
	return result, rows.Err()
}
