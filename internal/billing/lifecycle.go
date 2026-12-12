package billing

import (
	"context"
	"log"
	"net"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Не доверяем Host из HTTP-запроса. Проверяем адрес привязки сервера.
func testPayments(_ context.Context) bool {
	host, _, err := net.SplitHostPort(os.Getenv("BASE_URL"))
	return err == nil && net.ParseIP(host).IsLoopback() && os.Getenv("APP_ENV") == "local" && os.Getenv("BILLING_TEST_PAYMENTS") == "true"
}

func Run(ctx context.Context, pool *pgxpool.Pool) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := processDue(ctx, pool); err != nil && ctx.Err() == nil {
			log.Printf("billing maintenance: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func processDue(ctx context.Context, pool *pgxpool.Pool) error {
	cleanup := os.Getenv("BILLING_RETENTION_ENABLED") == "true"
	rows, err := pool.Query(ctx, `SELECT company_id FROM billing_access a JOIN billing_subscriptions s USING(company_id)
 WHERE ($1 AND s.auto_renew AND a.status='GRACE_PERIOD') OR ($2 AND a.delete_after<=now())
 OR EXISTS (SELECT 1 FROM billing_orders o JOIN billing_periods p ON p.order_id=o.id
 WHERE p.company_id=s.company_id AND p.starts_at<=now() AND cardinality(o.deactivate_users)>0 AND o.deactivated_at IS NULL)`, testPayments(ctx), cleanup)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, company := range ids {
		err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			var auto bool
			err := tx.QueryRow(ctx, "SELECT auto_renew FROM billing_subscriptions WHERE company_id=$1 FOR UPDATE SKIP LOCKED", company).Scan(&auto)
			if err == pgx.ErrNoRows {
				return nil
			}
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, "SELECT billing_deactivate_due($1)", company); err != nil {
				return err
			}
			if auto && testPayments(ctx) {
				if err = renew(ctx, tx, company); err != nil {
					return err
				}
			}
			if cleanup {
				return purgeExpired(ctx, tx, company)
			}
			return nil
		})
		if err != nil {
			log.Printf("billing maintenance %s: %v", company, err)
		}
	}
	return nil
}

// Повторная проверка под блокировкой подписки исключает удаление после продления.
func purgeExpired(ctx context.Context, tx pgx.Tx, company uuid.UUID) error {
	var eligible bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM billing_access WHERE company_id=$1 AND delete_after<=now()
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
		if _, err := tx.Exec(ctx, query, company); err != nil {
			return err
		}
	}
	return nil
}
