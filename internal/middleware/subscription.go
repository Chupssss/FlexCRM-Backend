package middleware

import (
	"context"
	"errors"
	"log"
	"net/http"

	"FlexCRM-Backend/internal/customerror"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Subscription проверяет текущий доступ к рабочим разделам уже после проверки JWT.
func Subscription(pool *pgxpool.Pool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		user, ok := UserFromContext(ctx)
		if !ok {
			customerror.SendError(w, &customerror.AppError{HTTPStatus: http.StatusUnauthorized, Code: "UNAUTHORIZED", Message: "Требуется авторизация"})
			return
		}
		// Перед первым запросом нового периода отключаем выбранных администратором сотрудников.
		batch := &pgx.Batch{}
		batch.Queue("SELECT billing_deactivate_due($1)", user.Company_id)
		batch.Queue(`
  SELECT a.status,u.role
  FROM users u
  JOIN billing_access a ON a.company_id=u.company_id
  WHERE u.company_id=$1 AND u.id=$2 AND u.is_active
 `, user.Company_id, user.User_id)
		results := pool.SendBatch(ctx, batch)
		var status string
		_, err := results.Exec()
		if err == nil {
			err = results.QueryRow().Scan(&status, &user.Role)
		}
		if closeErr := results.Close(); err == nil {
			err = closeErr
		}
		if errors.Is(err, pgx.ErrNoRows) {
			customerror.SendError(w, &customerror.AppError{HTTPStatus: http.StatusUnauthorized, Code: "UNAUTHORIZED", Message: "Требуется авторизация"})
			return
		}
		if err != nil {
			log.Printf("subscription access: %v", err)
			customerror.SendError(w, &customerror.AppError{HTTPStatus: http.StatusInternalServerError, Code: "INTERNAL_ERROR", Message: "Не удалось проверить подписку"})
			return
		}
		switch status {
		case "TRIAL", "ACTIVE", "GRACE_PERIOD":
			next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, userContextKey, user)))
		case "NO_SUBSCRIPTION":
			customerror.SendError(w, &customerror.AppError{HTTPStatus: http.StatusForbidden, Code: "SUBSCRIPTION_REQUIRED", Message: "Для выполнения действия необходимо выбрать тариф"})
		default:
			message := "Срок действия подписки закончился"
			if user.Role != "ADMIN" {
				message += ". Обратитесь к администратору компании"
			}
			customerror.SendError(w, &customerror.AppError{HTTPStatus: http.StatusForbidden, Code: "SUBSCRIPTION_EXPIRED", Message: message})
		}
	})
}
