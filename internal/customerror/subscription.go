package customerror

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5/pgconn"
)

// SendSubscriptionError обрабатывает ошибки проверки лимитов внутри транзакции.
func SendSubscriptionError(w http.ResponseWriter, err error, admin bool) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "P0001" {
		return false
	}
	appErr := &AppError{HTTPStatus: http.StatusConflict, Code: pgErr.Message}
	switch appErr.Code {
	case "USER_LIMIT_EXCEEDED":
		appErr.Message = "Достигнут лимит сотрудников"
	case "CLIENT_LIMIT_EXCEEDED":
		appErr.Message = "Достигнут лимит клиентской базы"
	case "PIPELINE_LIMIT_EXCEEDED":
		appErr.Message = "Достигнут лимит воронок"
	case "SUBSCRIPTION_REQUIRED":
		appErr.HTTPStatus = http.StatusForbidden
		appErr.Message = "Для выполнения действия необходимо выбрать тариф"
	case "SUBSCRIPTION_EXPIRED":
		appErr.HTTPStatus = http.StatusForbidden
		appErr.Message = "Срок действия подписки закончился"
	default:
		return false
	}
	if !admin {
		appErr.Message += ". Обратитесь к администратору компании"
	} else if json.Valid([]byte(pgErr.Detail)) {
		appErr.Details = json.RawMessage(pgErr.Detail)
	}
	SendError(w, appErr)
	return true
}
