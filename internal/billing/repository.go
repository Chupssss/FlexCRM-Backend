package billing

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type database interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// Repository owns SQL and transaction boundaries. A transaction-scoped repository
// is passed to the service callback, so all command writes share the same lock.
type Repository struct {
	db   database
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{db: pool, pool: pool} }

func (r *Repository) transaction(ctx context.Context, fn func(*Repository) error) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error { return fn(&Repository{db: tx}) })
}

func isMissing(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

func (r *Repository) deactivateDue(ctx context.Context, company uuid.UUID) error {
	_, err := r.db.Exec(ctx, "SELECT billing_deactivate_due($1)", company)
	return err
}

func (r *Repository) actorAccess(ctx context.Context, company, user uuid.UUID) (role, status string, err error) {
	err = r.db.QueryRow(ctx, `SELECT u.role,a.status FROM users u JOIN billing_access a USING(company_id)
 WHERE u.company_id=$1 AND u.id=$2 AND u.is_active`, company, user).Scan(&role, &status)
	return
}

func (r *Repository) lockSubscription(ctx context.Context, company uuid.UUID) error {
	return r.db.QueryRow(ctx, "SELECT company_id FROM billing_subscriptions WHERE company_id=$1 FOR UPDATE", company).Scan(&company)
}

func (r *Repository) savedCommand(ctx context.Context, company, key uuid.UUID) (v savedCommand, err error) {
	err = r.db.QueryRow(ctx, `SELECT operation,body_hash,http_status,response FROM billing_requests
 WHERE company_id=$1 AND request_key=$2`, company, key).Scan(&v.Operation, &v.Hash, &v.Code, &v.Body)
	return
}

func (r *Repository) saveCommand(ctx context.Context, company, key uuid.UUID, v savedCommand) error {
	_, err := r.db.Exec(ctx, `INSERT INTO billing_requests(company_id,request_key,operation,body_hash,http_status,response)
 VALUES($1,$2,$3,$4,$5,$6)`, company, key, v.Operation, v.Hash, v.Code, v.Body)
	return err
}

func (r *Repository) accessStatus(ctx context.Context, company uuid.UUID) (status string, err error) {
	err = r.db.QueryRow(ctx, "SELECT status FROM billing_access WHERE company_id=$1", company).Scan(&status)
	return
}

func (r *Repository) insertTrial(ctx context.Context, company uuid.UUID) error {
	_, err := r.db.Exec(ctx, `INSERT INTO billing_periods(company_id,plan_id,cycle,cycle_start,starts_at,ends_at)
 SELECT $1,id,'TRIAL',now(),now(),now()+interval '336 hours' FROM billing_plans WHERE code='TEAM'`, company)
	return err
}

func (r *Repository) incrementRevision(ctx context.Context, company uuid.UUID) error {
	_, err := r.db.Exec(ctx, "UPDATE billing_subscriptions SET revision=revision+1 WHERE company_id=$1", company)
	return err
}

func (r *Repository) setAutoRenew(ctx context.Context, company uuid.UUID, enabled bool) (bool, error) {
	tag, err := r.db.Exec(ctx, `UPDATE billing_subscriptions SET auto_renew=$2 WHERE company_id=$1
 AND (NOT $2 OR renewal_method_ref IS NOT NULL) AND EXISTS
 (SELECT 1 FROM billing_periods WHERE company_id=$1 AND cycle<>'TRIAL' AND ends_at>now())`, company, enabled)
	return tag.RowsAffected() != 0, err
}

func (r *Repository) currentBilling(ctx context.Context, company uuid.UUID) (s billingState, err error) {
	err = r.db.QueryRow(ctx, `SELECT s.revision,a.status,now(),coalesce(a.ends_at,now()),coalesce(a.expires_at,now()),
 coalesce(o.breakdown,'{}'),scheduled.breakdown,
 EXISTS(SELECT FROM billing_orders WHERE company_id=s.company_id AND state IN ('PENDING','REVIEW'))
 OR EXISTS(SELECT FROM billing_periods WHERE company_id=s.company_id AND starts_at>now())
 FROM billing_subscriptions s JOIN billing_access a USING(company_id)
 LEFT JOIN billing_periods p ON p.id=a.period_id
 LEFT JOIN billing_orders o ON o.id=p.order_id
 LEFT JOIN billing_orders scheduled ON scheduled.company_id=s.company_id AND scheduled.state='SCHEDULED'
 WHERE s.company_id=$1`, company).Scan(&s.Revision, &s.Status, &s.Now, &s.Ends, &s.Expires, &s.Active, &s.Scheduled, &s.Blocked)
	s.Now, s.Ends, s.Expires = s.Now.UTC(), s.Ends.UTC(), s.Expires.UTC()
	return
}

func (r *Repository) seatCounts(ctx context.Context, company uuid.UUID, ids []uuid.UUID) (active, selected int64, err error) {
	err = r.db.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE id=ANY($2::uuid[]) AND role <> 'ADMIN')
 FROM users WHERE company_id=$1 AND is_active`, company, ids).Scan(&active, &selected)
	return
}

func (r *Repository) seatOptions(ctx context.Context, company uuid.UUID) (options json.RawMessage, err error) {
	err = r.db.QueryRow(ctx, `SELECT coalesce(json_agg(json_build_object('id',id,'name',concat_ws(' ',first_name,last_name)) ORDER BY first_name,last_name,id),'[]'::json)
 FROM users WHERE company_id=$1 AND is_active AND role<>'ADMIN'`, company).Scan(&options)
	return
}

func (r *Repository) tariffs(ctx context.Context) ([]tariff, error) {
	rows, err := r.db.Query(ctx, "SELECT to_jsonb(p) FROM billing_plans p ORDER BY code")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[tariff])
}

func (r *Repository) insertQuote(ctx context.Context, company uuid.UUID, revision int64, kind string, c calculation) error {
	q := c.Quote
	t := q.Target
	_, err := r.db.Exec(ctx, `INSERT INTO billing_orders(id,company_id,revision,kind,plan_id,cycle,extra_users,client_packs,extra_pipelines,
 deactivate_users,effective_at,ends_at,due_now,recurring,breakdown,confirm_before)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,coalesce($10::uuid[],'{}'),$11,$12,$13,$14,$15,$16)`,
		q.ID, company, revision, kind, t.PlanID, t.Cycle, t.Packages.Users, t.Packages.Clients, t.Packages.Pipelines, t.Deactivate, q.Effective, q.Ends, q.Due, q.Recurring, c, q.ConfirmBefore)
	return err
}

func (r *Repository) order(ctx context.Context, company, id uuid.UUID) (v orderResponse, err error) {
	err = r.db.QueryRow(ctx, `SELECT o.id,o.state,o.breakdown->'quote',p.id FROM billing_orders o
 LEFT JOIN billing_payments p ON p.order_id=o.id
 WHERE o.company_id=$1 AND o.id=$2 ORDER BY p.created_at DESC LIMIT 1`, company, id).Scan(&v.ID, &v.State, &v.Quote, &v.Payment)
	return
}

func (r *Repository) cancelScheduled(ctx context.Context, company, id uuid.UUID) (bool, error) {
	tag, err := r.db.Exec(ctx, `UPDATE billing_orders SET state='CANCELED'
 WHERE company_id=$1 AND id=$2 AND state='SCHEDULED' AND effective_at>now()`, company, id)
	return tag.RowsAffected() != 0, err
}

func (r *Repository) lockQuote(ctx context.Context, company, id uuid.UUID) (c calculation, revision int64, state string, plan tariff, err error) {
	err = r.db.QueryRow(ctx, `SELECT o.breakdown,o.revision,o.state,to_jsonb(p)
 FROM billing_orders o JOIN billing_plans p ON p.id=o.plan_id
 WHERE o.company_id=$1 AND o.id=$2 FOR UPDATE OF o FOR SHARE OF p`, company, id).Scan(&c, &revision, &state, &plan)
	return
}

func (r *Repository) setOrderState(ctx context.Context, id uuid.UUID, state string) error {
	_, err := r.db.Exec(ctx, "UPDATE billing_orders SET state=$2 WHERE id=$1", id, state)
	return err
}

func (r *Repository) recordTestPayment(ctx context.Context, company uuid.UUID, q calculatedQuote, payment uuid.UUID) error {
	_, err := r.db.Exec(ctx, `INSERT INTO billing_payments(id,company_id,order_id,provider,external_id,amount,state,paid_at)
 VALUES($1,$2,$3,'test',$4,$5,'SUCCEEDED',now())`, payment, company, q.ID, payment.String(), q.Due)
	if err != nil {
		return err
	}
	_, err = r.db.Exec(ctx, `INSERT INTO billing_events(provider,event_id,payment_id) VALUES('test',$1,$2)`, payment.String(), payment)
	if err != nil {
		return err
	}
	_, err = r.db.Exec(ctx, `UPDATE billing_subscriptions SET renewal_method_ref=$2 WHERE company_id=$1`, company, "test:"+payment.String())
	return err
}

func (r *Repository) endPaidPeriod(ctx context.Context, company uuid.UUID) (int64, error) {
	tag, err := r.db.Exec(ctx, `UPDATE billing_periods SET ends_at=now()
 WHERE company_id=$1 AND starts_at<now() AND ends_at>now() AND cycle<>'TRIAL'`, company)
	return tag.RowsAffected(), err
}

func (r *Repository) applyOrder(ctx context.Context, c calculation) error {
	q := c.Quote
	_, err := r.db.Exec(ctx, `UPDATE billing_orders SET state='APPLIED',effective_at=$2,ends_at=$3,
 breakdown=$4 WHERE id=$1`, q.ID, q.Effective, q.Ends, c)
	return err
}

func (r *Repository) insertPaidPeriod(ctx context.Context, company uuid.UUID, c calculation) error {
	q := c.Quote
	t := q.Target
	_, err := r.db.Exec(ctx, `INSERT INTO billing_periods(company_id,order_id,plan_id,cycle,extra_users,client_packs,extra_pipelines,
 cycle_start,starts_at,ends_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		company, q.ID, t.PlanID, t.Cycle, t.Packages.Users, t.Packages.Clients, t.Packages.Pipelines, c.CycleStart, q.Effective, q.Ends)
	return err
}

func (r *Repository) activeSeats(ctx context.Context, company uuid.UUID, ids []uuid.UUID) (count int64, active []uuid.UUID, err error) {
	err = r.db.QueryRow(ctx, `SELECT count(*),array_agg(id) FILTER(WHERE id=ANY($2::uuid[]) AND role<>'ADMIN')
 FROM users WHERE company_id=$1 AND is_active`, company, ids).Scan(&count, &active)
	return
}

func (r *Repository) trialWindow(ctx context.Context, company uuid.UUID) (id uuid.UUID, now time.Time, err error) {
	err = r.db.QueryRow(ctx, `SELECT period_id,now() FROM billing_access WHERE company_id=$1 AND status='TRIAL'`, company).Scan(&id, &now)
	return
}

func (r *Repository) lockPrepaid(ctx context.Context, company uuid.UUID) (p prepaidPeriod, err error) {
	err = r.db.QueryRow(ctx, `SELECT p.id,p.order_id,p.cycle,o.breakdown FROM billing_periods p JOIN billing_orders o ON o.id=p.order_id AND o.company_id=p.company_id
 WHERE p.company_id=$1 AND p.starts_at>now() ORDER BY p.starts_at LIMIT 1 FOR UPDATE OF p,o`, company).Scan(&p.ID, &p.OrderID, &p.Cycle, &p.Calculation)
	return
}

func (r *Repository) hasTestPayment(ctx context.Context, company, order uuid.UUID) (found bool, err error) {
	err = r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM billing_payments WHERE company_id=$1 AND order_id=$2 AND provider='test' AND state='SUCCEEDED')`, company, order).Scan(&found)
	return
}

func (r *Repository) shiftTrialToPast(ctx context.Context, company, id uuid.UUID) error {
	_, err := r.db.Exec(ctx, `UPDATE billing_periods SET starts_at=now()-interval '336 hours'-interval '1 second',
 cycle_start=now()-interval '336 hours'-interval '1 second',ends_at=now()-interval '1 second'
 WHERE id=$1 AND company_id=$2 AND cycle='TRIAL'`, id, company)
	return err
}

func (r *Repository) movePrepaid(ctx context.Context, company uuid.UUID, p prepaidPeriod) error {
	c := p.Calculation
	q := c.Quote
	_, err := r.db.Exec(ctx, `UPDATE billing_periods SET starts_at=$3,cycle_start=$3,ends_at=$4 WHERE company_id=$1 AND id=$2`, company, p.ID, q.Effective, q.Ends)
	if err != nil {
		return err
	}
	_, err = r.db.Exec(ctx, `UPDATE billing_orders SET effective_at=$3,ends_at=$4,breakdown=$5 WHERE company_id=$1 AND id=$2`, company, p.OrderID, q.Effective, q.Ends, c)
	return err
}
func (r *Repository) dueCompanies(ctx context.Context, testMode, cleanup bool) ([]uuid.UUID, error) {
	rows, err := r.db.Query(ctx, `SELECT company_id FROM billing_access a JOIN billing_subscriptions s USING(company_id)
 WHERE ($1 AND s.auto_renew AND a.status='GRACE_PERIOD') OR ($2 AND a.delete_after<=now())
 OR EXISTS (SELECT 1 FROM billing_orders o JOIN billing_periods p ON p.order_id=o.id
 WHERE p.company_id=s.company_id AND p.starts_at<=now() AND cardinality(o.deactivate_users)>0 AND o.deactivated_at IS NULL)`, testMode, cleanup)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

func (r *Repository) tryLockSubscription(ctx context.Context, company uuid.UUID) (auto bool, err error) {
	err = r.db.QueryRow(ctx, "SELECT auto_renew FROM billing_subscriptions WHERE company_id=$1 FOR UPDATE SKIP LOCKED", company).Scan(&auto)
	return
}

func (r *Repository) purgeExpired(ctx context.Context, company uuid.UUID) error {
	var eligible bool
	err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM billing_access WHERE company_id=$1 AND delete_after<=now()
 AND NOT EXISTS(SELECT 1 FROM billing_periods WHERE company_id=$1 AND ends_at>now())
 AND NOT EXISTS(SELECT 1 FROM billing_orders WHERE company_id=$1 AND state IN ('PENDING','REVIEW'))
 AND NOT EXISTS(SELECT 1 FROM billing_payments WHERE company_id=$1 AND state IN ('PENDING','REVIEW')))`, company).Scan(&eligible)
	if err != nil || !eligible {
		return err
	}
	for _, query := range []string{
		"DELETE FROM billing_events WHERE payment_id IN (SELECT id FROM billing_payments WHERE company_id=$1)",
		"DELETE FROM billing_requests WHERE company_id=$1",
		"DELETE FROM billing_payments WHERE company_id=$1",
		"DELETE FROM billing_periods WHERE company_id=$1",
		"DELETE FROM billing_orders WHERE company_id=$1",
		"DELETE FROM activities WHERE company_id=$1",
		"DELETE FROM comments WHERE company_id=$1",
		"DELETE FROM tasks WHERE company_id=$1",
		"DELETE FROM deals WHERE company_id=$1",
		"DELETE FROM pipeline_stages WHERE pipeline_id IN (SELECT id FROM pipelines WHERE company_id=$1)",
		"DELETE FROM pipelines WHERE company_id=$1",
		"DELETE FROM contacts WHERE client_id IN (SELECT id FROM clients WHERE company_id=$1)",
		"DELETE FROM client_tags WHERE client_id IN (SELECT id FROM clients WHERE company_id=$1)",
		"DELETE FROM clients WHERE company_id=$1",
		"DELETE FROM tags WHERE company_id=$1",
		"DELETE FROM users WHERE company_id=$1",
		"DELETE FROM billing_subscriptions WHERE company_id=$1",
		"DELETE FROM companies WHERE id=$1",
	} {
		if _, err := r.db.Exec(ctx, query, company); err != nil {
			return err
		}
	}
	return nil
}
func (r *Repository) plans(ctx context.Context) ([]planResponse, error) {
	rows, err := r.db.Query(ctx, `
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

func (r *Repository) subscriptionSnapshot(ctx context.Context, company uuid.UUID) (v subscriptionSnapshot, err error) {
	s := &v.Response
	err = r.db.QueryRow(ctx, `SELECT a.status,s.auto_renew,a.delete_after,a.period_id,
 CASE WHEN a.status='GRACE_PERIOD' THEN a.expires_at END,
 EXISTS(SELECT 1 FROM billing_periods WHERE company_id=$1 AND cycle='TRIAL'),
 (SELECT id FROM billing_periods WHERE company_id=$1 AND starts_at>now() ORDER BY starts_at LIMIT 1),
 (SELECT id FROM billing_orders WHERE company_id=$1 AND state='SCHEDULED')
 FROM billing_access a JOIN billing_subscriptions s USING(company_id)
 WHERE a.company_id=$1`, company).Scan(&s.Access.Status, &s.AutoRenew, &s.DeleteAfter, &v.Current, &s.GraceEndsAt, &s.TrialUsed, &v.Prepaid, &v.Scheduled)
	return
}

func (r *Repository) period(ctx context.Context, company, id uuid.UUID) (p periodResponse, base capacity, recurring *int64, err error) {
	err = r.db.QueryRow(ctx, `SELECT p.plan_id,l.code,p.cycle,p.cycle_start,p.starts_at,p.ends_at,
 p.extra_users,p.client_packs,p.extra_pipelines,l.users_limit,l.clients_limit,l.pipelines_limit,o.recurring
 FROM billing_periods p JOIN billing_limits l ON l.period_id=p.id
 LEFT JOIN billing_orders o ON o.id=p.order_id WHERE p.company_id=$1 AND p.id=$2`, company, id).Scan(&p.PlanID, &p.Plan, &p.Cycle, &p.CycleStart, &p.StartsAt, &p.EndsAt,
		&p.Packages.Users, &p.Packages.Clients, &p.Packages.Pipelines, &base.users, &base.clients, &base.pipelines, &recurring)
	return
}

func (r *Repository) usageCounts(ctx context.Context, company uuid.UUID) (used capacity, err error) {
	err = r.db.QueryRow(ctx, `SELECT (SELECT count(*) FROM users WHERE company_id=$1 AND is_active),
 (SELECT count(*) FROM clients WHERE company_id=$1)+
 (SELECT count(*) FROM contacts t JOIN clients c ON c.id=t.client_id WHERE c.company_id=$1),
 (SELECT count(*) FROM pipelines WHERE company_id=$1)`, company).Scan(&used.users, &used.clients, &used.pipelines)
	return
}

func (r *Repository) paymentTime(ctx context.Context, company, id uuid.UUID) (at *time.Time, err error) {
	err = r.db.QueryRow(ctx, "SELECT created_at FROM billing_payments WHERE company_id=$1 AND id=$2", company, id).Scan(&at)
	return
}

func (r *Repository) payments(ctx context.Context, company uuid.UUID, lastTime *time.Time, lastID uuid.UUID, limit int) ([]paymentResponse, error) {
	rows, err := r.db.Query(ctx, `SELECT id,order_id,amount,state,created_at,paid_at FROM billing_payments
 WHERE company_id=$1 AND ($2::timestamptz IS NULL OR created_at<$2 OR (created_at=$2 AND id>$3))
 ORDER BY created_at DESC,id LIMIT $4`, company, lastTime, lastID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]paymentResponse, 0, limit)
	for rows.Next() {
		var v paymentResponse
		if err := rows.Scan(&v.ID, &v.OrderID, &v.Amount, &v.State, &v.CreatedAt, &v.PaidAt); err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}
