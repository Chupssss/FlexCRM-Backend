package middleware

import (
	"FlexCRM-Backend/internal/customerror"
	"net/http"
	"slices"
)

// RequireRoles runs after Auth and Subscription, which refreshes the database role.
func RequireRoles(next http.Handler, roles ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := UserFromContext(r.Context())
		if !ok {
			customerror.SendError(w, &customerror.AppError{HTTPStatus: 401, Code: "UNAUTHORIZED", Message: "Требуется авторизация"})
			return
		}
		if !slices.Contains(roles, user.Role) {
			customerror.SendError(w, &customerror.AppError{HTTPStatus: 403, Code: "FORBIDDEN", Message: "Недостаточно прав"})
			return
		}
		next.ServeHTTP(w, r)
	})
}
