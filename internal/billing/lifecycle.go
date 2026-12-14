package billing

import (
	"context"
	"log"
	"net"
	"os"
	"time"
)

// Не доверяем Host из HTTP-запроса. Проверяем адрес привязки сервера.
func testPayments(_ context.Context) bool {
	host, _, err := net.SplitHostPort(os.Getenv("BASE_URL"))
	return err == nil && net.ParseIP(host).IsLoopback() && os.Getenv("APP_ENV") == "local" && os.Getenv("BILLING_TEST_PAYMENTS") == "true"
}

func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := s.ProcessDue(ctx); err != nil && ctx.Err() == nil {
			log.Printf("billing maintenance: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) ProcessDue(ctx context.Context) error {
	cleanup := os.Getenv("BILLING_RETENTION_ENABLED") == "true"
	ids, err := s.repo.dueCompanies(ctx, testPayments(ctx), cleanup)
	if err != nil {
		return err
	}
	for _, company := range ids {
		err = s.repo.transaction(ctx, func(repo *Repository) error {
			auto, err := repo.tryLockSubscription(ctx, company)
			if isMissing(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if err = repo.deactivateDue(ctx, company); err != nil {
				return err
			}
			if auto && testPayments(ctx) {
				if err = NewService(repo).renew(ctx, company); err != nil {
					return err
				}
			}
			if cleanup {
				return repo.purgeExpired(ctx, company)
			}
			return nil
		})
		if err != nil {
			log.Printf("billing maintenance %s: %v", company, err)
		}
	}
	return nil
}
