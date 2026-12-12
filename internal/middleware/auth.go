package middleware

import (
	"context"
	"log"
	"net/http"

	"FlexCRM-Backend/internal/customerror"
	"FlexCRM-Backend/internal/token"

	"github.com/google/uuid"
)

type contextKey string

const userContextKey contextKey = "current_user"

type CurrentUser struct {
	User_id        uuid.UUID
	Company_id     uuid.UUID
	Role           string
	SessionVersion int64
}

func (u CurrentUser) CanReadStaff() bool {
	return u.Role == "ADMIN" || u.Role == "MANAGER"
}

type AccountState struct {
	Role           string
	Active         bool
	SessionVersion int64
}

type LookupAccount func(ctx context.Context, userID, companyID uuid.UUID) (AccountState, error)

func Auth(manager *token.TokenManager, lookup LookupAccount) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			unauthorized := &customerror.AppError{HTTPStatus: 401, Code: "UNAUTHORIZED", Message: "Требуется авторизация"}
			accessToken, err := r.Cookie("access-token")
			if err != nil {
				customerror.SendError(w, unauthorized)
				return
			}
			claims, err := manager.VerifyToken(accessToken.Value)
			if err != nil || claims.User_id == uuid.Nil || claims.Company_id == uuid.Nil {
				customerror.SendError(w, unauthorized)
				return
			}
			if lookup == nil {
				customerror.SendError(w, &customerror.AppError{HTTPStatus: 500, Code: "INTERNAL_ERROR", Message: "Не удалось проверить сессию"})
				return
			}
			account, err := lookup(r.Context(), claims.User_id, claims.Company_id)
			if err != nil {
				log.Printf("verify session account: %v", err)
				customerror.SendError(w, &customerror.AppError{HTTPStatus: 500, Code: "INTERNAL_ERROR", Message: "Не удалось проверить сессию"})
				return
			}
			if account.Role == "" {
				customerror.SendError(w, unauthorized)
				return
			}
			if !account.Active {
				customerror.SendError(w, &customerror.AppError{HTTPStatus: 403, Code: "USER_INACTIVE", Message: "Пользователь деактивирован"})
				return
			}
			if account.SessionVersion != claims.SessionVersion {
				customerror.SendError(w, unauthorized)
				return
			}
			ctx := context.WithValue(r.Context(), userContextKey, CurrentUser{
				User_id: claims.User_id, Company_id: claims.Company_id,
				Role: account.Role, SessionVersion: account.SessionVersion,
			})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func UserFromContext(ctx context.Context) (CurrentUser, bool) {
	user, ok := ctx.Value(userContextKey).(CurrentUser)
	return user, ok
}

func CompanyIDFromContext(ctx context.Context) (uuid.UUID, bool) {
	user, ok := UserFromContext(ctx)
	if !ok {
		return uuid.Nil, false
	}
	return user.Company_id, true
}
