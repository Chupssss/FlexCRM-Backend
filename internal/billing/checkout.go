package billing

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Вызывается после блокировки подписки в транзакции команды.
func confirm(ctx context.Context, tx pgx.Tx, company, id uuid.UUID) (any, error) {
	s, err := currentBilling(ctx, tx, company)
	if err != nil {
		return nil, err
	}
	var c calculation
	var plan tariff
	var state string
	var revision int64
	err = tx.QueryRow(ctx, `SELECT o.breakdown,o.revision,o.state,to_jsonb(p)
 FROM billing_orders o JOIN billing_plans p ON p.id=o.plan_id
 WHERE o.company_id=$1 AND o.id=$2 FOR UPDATE OF o FOR SHARE OF p`, company, id).Scan(&c, &revision, &state, &plan)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, missingOrder()
	}
	if err != nil {
		return nil, err
	}
	q := c.Quote
	if state != "QUOTED" || revision != s.Revision || c.Status != s.Status || !s.Now.Before(q.ConfirmBefore) || c.Plan != plan {
		return nil, staleQuote()
	}
	if s.Blocked {
		return nil, pendingChange()
	}
	if err = checkSeats(ctx, tx, company, q.Target, plan.Users+q.Target.Packages.Users); err != nil {
		return nil, err
	}
	if c.Scheduled {
		if s.Scheduled != nil {
			return nil, pendingChange()
		}
		_, err = tx.Exec(ctx, `UPDATE billing_orders SET state='SCHEDULED' WHERE id=$1`, id)
	} else {
		if q.Due > 0 {
			if !testPayments(ctx) {
				return nil, failure(402, "PAYMENT_FAILED", "Оплата не подключена")
			}
			if err = recordTestPayment(ctx, tx, company, q); err != nil {
				return nil, err
			}
		}
		err = activate(ctx, tx, company, s, c)
	}
	if err != nil {
		return nil, err
	}
	return finishOrder(ctx, tx, company, id)
}

func recordTestPayment(ctx context.Context, tx pgx.Tx, company uuid.UUID, q calculatedQuote) error {
	payment := uuid.New()
	_, err := tx.Exec(ctx, `INSERT INTO billing_payments(id,company_id,order_id,provider,external_id,amount,state,paid_at)
 VALUES($1,$2,$3,'test',$4,$5,'SUCCEEDED',now())`, payment, company, q.ID, payment.String(), q.Due)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO billing_events(provider,event_id,payment_id) VALUES('test',$1,$2)`, payment.String(), payment)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE billing_subscriptions SET renewal_method_ref=$2 WHERE company_id=$1`, company, "test:"+payment.String())
	return err
}

func activate(ctx context.Context, tx pgx.Tx, company uuid.UUID, s billingState, c calculation) error {
	q := c.Quote
	t := q.Target
	// Для TRIAL и GRACE_PERIOD сохраняем известную границу периодов.
	switch s.Status {
	case "NO_SUBSCRIPTION", "EXPIRED":
		q.Effective, c.CycleStart = s.Now, s.Now
		q.Ends = cycleEnd(s.Now, t.Cycle)
	case "ACTIVE":
		q.Effective = s.Now
		tag, err := tx.Exec(ctx, `UPDATE billing_periods SET ends_at=now()
 WHERE company_id=$1 AND starts_at<now() AND ends_at>now() AND cycle<>'TRIAL'`, company)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return staleQuote()
		}
	}
	if s.Scheduled != nil {
		scheduled := s.Scheduled.Quote.Target
		state := "CANCELED"
		if t.PlanID == scheduled.PlanID && t.Cycle == scheduled.Cycle && t.Packages == scheduled.Packages {
			state = "APPLIED"
		}
		if _, err := tx.Exec(ctx, `UPDATE billing_orders SET state=$2 WHERE id=$1`, s.Scheduled.Quote.ID, state); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE billing_orders SET state='APPLIED',effective_at=$2,ends_at=$3,
 breakdown=jsonb_set(breakdown,'{cycle_start}',to_jsonb($4::timestamptz)) WHERE id=$1`, q.ID, q.Effective, q.Ends, c.CycleStart)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO billing_periods(company_id,order_id,plan_id,cycle,extra_users,client_packs,extra_pipelines,
 cycle_start,starts_at,ends_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		company, q.ID, t.PlanID, t.Cycle, t.Packages.Users, t.Packages.Clients, t.Packages.Pipelines, c.CycleStart, q.Effective, q.Ends)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "SELECT billing_deactivate_due($1)", company)
	return err
}

// Автопродление использует тот же расчёт и те же проверки, что и ручная оплата.
func renew(ctx context.Context, tx pgx.Tx, company uuid.UUID) error {
	s, err := currentBilling(ctx, tx, company)
	if err != nil {
		return err
	}
	if s.Status != "GRACE_PERIOD" {
		return nil
	}
	t := s.Active.Quote.Target
	t.Deactivate = nil
	if s.Scheduled != nil {
		t = s.Scheduled.Quote.Target
		// До границы периода часть сотрудников могли деактивировать вручную.
		var count int64
		var active []uuid.UUID
		err = tx.QueryRow(ctx, `SELECT count(*),array_agg(id) FILTER(WHERE id=ANY($2::uuid[]) AND role<>'ADMIN')
 FROM users WHERE company_id=$1 AND is_active`, company, t.Deactivate).Scan(&count, &active)
		if err != nil {
			return err
		}
		excess := max(0, count-s.Scheduled.Plan.Users-t.Packages.Users)
		t.Deactivate = slices.Clone(active[:min(int64(len(active)), excess)])
	}
	q, err := createQuote(ctx, tx, company, "RENEW", t)
	if err != nil {
		return err
	}
	_, err = confirm(ctx, tx, company, q.ID)
	return err
}
