package billing

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type billingState struct {
	Revision           int64
	Status             string
	Now, Ends, Expires time.Time
	Active             calculation
	Scheduled          *calculation
	Blocked            bool
}

func currentBilling(ctx context.Context, tx pgx.Tx, company uuid.UUID) (billingState, error) {
	var s billingState
	err := tx.QueryRow(ctx, `
 SELECT s.revision,a.status,now(),coalesce(a.ends_at,now()),coalesce(a.expires_at,now()),
 coalesce(o.breakdown,'{}'),scheduled.breakdown,
 EXISTS(SELECT FROM billing_orders WHERE company_id=s.company_id AND state IN ('PENDING','REVIEW'))
 OR EXISTS(SELECT FROM billing_periods WHERE company_id=s.company_id AND starts_at>now())
 FROM billing_subscriptions s JOIN billing_access a USING(company_id)
 LEFT JOIN billing_periods p ON p.id=a.period_id
 LEFT JOIN billing_orders o ON o.id=p.order_id
 LEFT JOIN billing_orders scheduled ON scheduled.company_id=s.company_id AND scheduled.state='SCHEDULED'
 WHERE s.company_id=$1`, company).Scan(&s.Revision, &s.Status, &s.Now, &s.Ends, &s.Expires, &s.Active, &s.Scheduled, &s.Blocked)
	s.Now, s.Ends, s.Expires = s.Now.UTC(), s.Ends.UTC(), s.Expires.UTC()
	return s, err
}

func checkSeats(ctx context.Context, tx pgx.Tx, company uuid.UUID, t target, limit int64) error {
	var active, selected int64
	err := tx.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE id=ANY($2::uuid[]) AND role <> 'ADMIN')
 FROM users WHERE company_id=$1 AND is_active`, company, t.Deactivate).Scan(&active, &selected)
	if err != nil {
		return err
	}
	if selected != int64(len(t.Deactivate)) || selected != max(0, active-limit) {
		// При EXPIRED список CRM закрыт. Для выбора мест при оплате нужны только ID и имена.
		var options json.RawMessage
		err = tx.QueryRow(ctx, `SELECT coalesce(json_agg(json_build_object('id',id,'name',concat_ws(' ',first_name,last_name)) ORDER BY first_name,last_name,id),'[]'::json)
 FROM users WHERE company_id=$1 AND is_active AND role<>'ADMIN'`, company).Scan(&options)
		if err != nil {
			return err
		}
		return &apiError{Status: 409, Code: "PLAN_DOWNGRADE_CONFLICT", Message: "Укажите сотрудников для освобождения недостающих мест",
			Details: map[string]any{"resource": "users", "current": active, "limit": limit, "required_deactivations": max(0, active-limit), "seat_options": options}}
	}
	return nil
}

func quote(ctx context.Context, tx pgx.Tx, company uuid.UUID, req QuoteRequest) (any, error) {
	r := req.Target
	p := r.Packages
	if p.Users == nil || p.Clients == nil || p.Pipelines == nil {
		return nil, invalidQuote()
	}
	return createQuote(ctx, tx, company, req.Kind, target{r.PlanID, r.Cycle, packages{*p.Users, *p.Clients, *p.Pipelines}, r.Deactivate})
}

func pendingChange() error {
	return failure(409, "CHANGE_PENDING", "У компании уже есть ожидающее изменение подписки")
}

func createQuote(ctx context.Context, tx pgx.Tx, company uuid.UUID, kind string, t target) (calculatedQuote, error) {
	var q calculatedQuote
	s, err := currentBilling(ctx, tx, company)
	if err != nil {
		return q, err
	}
	if s.Blocked || (s.Scheduled != nil && kind != "RENEW") {
		return q, pendingChange()
	}
	rows, err := tx.Query(ctx, "SELECT to_jsonb(p) FROM billing_plans p ORDER BY code")
	if err != nil {
		return q, err
	}
	catalog, err := pgx.CollectRows(rows, pgx.RowTo[tariff])
	if err != nil {
		return q, err
	}
	index := slices.IndexFunc(catalog, func(p tariff) bool { return p.ID == t.PlanID })
	if index < 0 {
		return q, invalidQuote()
	}
	plan := catalog[index]
	price, err := plan.price(t)
	if err != nil {
		return q, err
	}
	c := calculation{Plan: plan, Status: s.Status}
	q = calculatedQuote{ID: uuid.New(), Target: t, Recurring: price, Effective: s.Now, ConfirmBefore: s.Now.Add(15 * time.Minute), Due: price, Remainder: price}
	capacity := plan.limits(t.Packages)
	switch s.Status {
	case "NO_SUBSCRIPTION", "TRIAL":
		if kind != "PURCHASE" {
			return q, invalidQuote()
		}
		if s.Status == "TRIAL" {
			if t.Packages != (packages{}) {
				return q, failure(409, "TRIAL_ADDONS_UNAVAILABLE", "Дополнительные пакеты недоступны на пробном периоде")
			}
			q.Effective = s.Ends
			if q.ConfirmBefore.After(s.Ends) {
				q.ConfirmBefore = s.Ends
			}
		}
	case "GRACE_PERIOD", "EXPIRED":
		if kind != "RENEW" {
			return q, invalidQuote()
		}
		if s.Status == "GRACE_PERIOD" {
			q.Effective = s.Ends
			if q.ConfirmBefore.After(s.Expires) {
				q.ConfirmBefore = s.Expires
			}
		}
	case "ACTIVE":
		if kind != "CHANGE" {
			return q, invalidQuote()
		}
		old := s.Active.Quote
		if t.PlanID == old.Target.PlanID && t.Cycle == old.Target.Cycle && t.Packages == old.Target.Packages {
			return q, invalidQuote()
		}
		if q.ConfirmBefore.After(s.Ends) {
			q.ConfirmBefore = s.Ends
		}
		if t.Cycle != old.Target.Cycle || price <= old.Recurring || !capacity.covers(s.Active.Plan.limits(old.Target.Packages)) || plan.Users < s.Active.Plan.Users {
			q.Due, q.Remainder = 0, 0
			q.Effective = s.Ends
			c.Scheduled = true
		} else {
			c.CycleStart = s.Active.CycleStart
			q.Ends = s.Ends
			remaining, period := s.Ends.Sub(s.Now), s.Ends.Sub(c.CycleStart)
			if period <= 0 || remaining > period {
				return q, invalidQuote()
			}
			q.Due = prorate(price-old.Recurring, remaining, period)
			q.Credit = prorate(old.Recurring, remaining, period)
			q.Remainder = q.Credit + q.Due
		}
	default:
		return q, invalidQuote()
	}
	if q.Ends.IsZero() {
		q.Ends = cycleEnd(q.Effective, t.Cycle)
		c.CycleStart = q.Effective
	}
	if err = checkSeats(ctx, tx, company, t, capacity.users); err != nil {
		return q, err
	}
	if s.Status != "TRIAL" {
		q.recommend(catalog, capacity)
	}
	c.Quote = q
	_, err = tx.Exec(ctx, `INSERT INTO billing_orders(id,company_id,revision,kind,plan_id,cycle,extra_users,client_packs,extra_pipelines,
 deactivate_users,effective_at,ends_at,due_now,recurring,breakdown,confirm_before)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,coalesce($10::uuid[],'{}'),$11,$12,$13,$14,$15,$16)`,
		q.ID, company, s.Revision, kind, t.PlanID, t.Cycle, t.Packages.Users, t.Packages.Clients, t.Packages.Pipelines, t.Deactivate, q.Effective, q.Ends, q.Due, q.Recurring, c, q.ConfirmBefore)
	return q, err
}

type orderResponse struct {
	ID      uuid.UUID       `json:"id"`
	State   string          `json:"state"`
	Quote   calculatedQuote `json:"quote"`
	Payment *uuid.UUID      `json:"payment_id,omitempty"`
}

func order(ctx context.Context, db database, company, id uuid.UUID) (any, error) {
	var result orderResponse
	err := db.QueryRow(ctx, `SELECT o.id,o.state,o.breakdown->'quote',p.id FROM billing_orders o
 LEFT JOIN billing_payments p ON p.order_id=o.id
 WHERE o.company_id=$1 AND o.id=$2 ORDER BY p.created_at DESC LIMIT 1`, company, id).Scan(&result.ID, &result.State, &result.Quote, &result.Payment)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, missingOrder()
	}
	return result, err
}

func missingOrder() error { return failure(404, "NOT_FOUND", "Заказ не найден") }
func staleQuote() error {
	return failure(409, "QUOTE_STALE", "Расчёт устарел, пересчитайте стоимость")
}

func cancelOrder(ctx context.Context, tx pgx.Tx, company, id uuid.UUID) (any, error) {
	tag, err := tx.Exec(ctx, `UPDATE billing_orders SET state='CANCELED'
 WHERE company_id=$1 AND id=$2 AND state='SCHEDULED' AND effective_at>now()`, company, id)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		if _, err = order(ctx, tx, company, id); err != nil {
			return nil, err
		}
		return nil, staleQuote()
	}
	return finishOrder(ctx, tx, company, id)
}

func finishOrder(ctx context.Context, tx pgx.Tx, company, id uuid.UUID) (any, error) {
	if _, err := tx.Exec(ctx, `UPDATE billing_subscriptions SET revision=revision+1 WHERE company_id=$1`, company); err != nil {
		return nil, err
	}
	return order(ctx, tx, company, id)
}
