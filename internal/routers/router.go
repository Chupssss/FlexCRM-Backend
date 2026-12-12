package routers

import (
	"net/http"

	"FlexCRM-Backend/internal/auth"
	"FlexCRM-Backend/internal/clients"
	"FlexCRM-Backend/internal/deals"
	"FlexCRM-Backend/internal/general"
	"FlexCRM-Backend/internal/health"
	"FlexCRM-Backend/internal/middleware"
	"FlexCRM-Backend/internal/pipelines"
	"FlexCRM-Backend/internal/token"
	"FlexCRM-Backend/internal/users"
)

type Dependencies struct {
	GeneralHandler   *general.Handler
	DealsHandler     *deals.Handler
	HealthHandler    *health.Handler
	AuthHandler      *auth.Handler
	ClientsHandler   *clients.Handler
	Tokenmanager     *token.TokenManager
	LookupAccount    middleware.LookupAccount
	UsersHandler     *users.Handler
	PipelinesHandler *pipelines.Handler
}

func SetupRouter(mux *http.ServeMux, deps Dependencies) {
	requireAuth := middleware.Auth(deps.Tokenmanager, deps.LookupAccount)
	// Health
	mux.HandleFunc("GET /api/health", deps.HealthHandler.HealthCheck)
	mux.HandleFunc("GET /api/health/{$}", deps.HealthHandler.HealthCheck)

	// Auth
	mux.HandleFunc("POST /api/register", deps.AuthHandler.Register)
	mux.HandleFunc("POST /api/login", deps.AuthHandler.Login)
	mux.HandleFunc("POST /api/logout", deps.AuthHandler.LogOut)
	mux.HandleFunc("POST /api/refresh", deps.AuthHandler.Refresh)

	mux.Handle(
		"POST /api/register/user",
		requireAuth(
			http.HandlerFunc(deps.AuthHandler.RegisterUser),
		),
	)

	// Главная страница
	generalHandler := requireAuth(http.HandlerFunc(deps.GeneralHandler.Get))
	mux.Handle("GET /api/general", generalHandler)
	mux.Handle("GET /api/general/{$}", generalHandler)

	// Сделки
	dealRoutes := []struct {
		pattern string
		handler http.HandlerFunc
	}{
		{"GET /api/deals", deps.DealsHandler.GetBoard},
		{"POST /api/deals", deps.DealsHandler.Create},
		{"PATCH /api/deals/{id}", deps.DealsHandler.Update},
		{"PATCH /api/deals/{id}/stage", deps.DealsHandler.MoveStage},
		{"DELETE /api/deals/{id}", deps.DealsHandler.Delete},
	}
	for _, route := range dealRoutes {
		handler := requireAuth(route.handler)
		mux.Handle(route.pattern, handler)
		mux.Handle(route.pattern+"/{$}", handler)
	}

	// Clients
	h := deps.ClientsHandler

	clientRoutes := []struct {
		method  string
		path    string
		handler http.HandlerFunc
	}{
		{"GET", "", h.GetAll},
		{"POST", "", h.Create},
		{"GET", "/{id}", h.GetByID},
		{"PUT", "/{id}", h.Update},
		{"DELETE", "/{id}", h.Delete},
		{"GET", "/{id}/contacts", h.GetContacts},
		{"POST", "/{id}/contacts", h.SaveContact},
		{"PUT", "/{id}/contacts/{contact_id}", h.SaveContact},
		{"DELETE", "/{id}/contacts/{contact_id}", h.DeleteContact},
		{"GET", "/{id}/comments", h.GetComments},
		{"POST", "/{id}/comments", h.SaveComment},
		{"PUT", "/{id}/comments/{comment_id}", h.SaveComment},
		{"DELETE", "/{id}/comments/{comment_id}", h.DeleteComment},
		{"GET", "/{id}/tags", h.GetClientTags},
		{"PUT", "/{id}/tags", h.SetTags},
	}

	for _, prefix := range []string{"/api/clients", "/api/v1/clients"} {
		for _, route := range clientRoutes {
			handler := requireAuth(route.handler)
			mux.Handle(
				route.method+" "+prefix+route.path,
				handler,
			)
			mux.Handle(
				route.method+" "+prefix+route.path+"/{$}",
				handler,
			)
		}
	}

	mux.HandleFunc("POST /api/auth/forgot-password", deps.AuthHandler.ForgotPassword)
	mux.HandleFunc("POST /api/auth/reset-password", deps.AuthHandler.ResetPassword)
	for _, prefix := range []string{"/api", "/api/v1"} {
		for _, suffix := range []string{"", "/{$}"} {
			mux.Handle("GET "+prefix+"/me"+suffix, requireAuth(http.HandlerFunc(deps.UsersHandler.Me)))
			mux.Handle("PATCH "+prefix+"/me/email"+suffix, requireAuth(http.HandlerFunc(deps.AuthHandler.ChangeEmail)))
			mux.Handle("PATCH "+prefix+"/me/password"+suffix, requireAuth(http.HandlerFunc(deps.AuthHandler.ChangePassword)))
		}
	}

	// Users
	usersHandler := deps.UsersHandler

	userRoutes := []struct {
		method  string
		path    string
		handler http.HandlerFunc
	}{
		{"GET", "", usersHandler.GetAll},
		{"GET", "/{id}", usersHandler.GetById},
		{"POST", "", usersHandler.Create},
		{"PATCH", "/{id}", usersHandler.Update},
	}

	for _, prefix := range []string{"/api/users", "/api/v1/users"} {
		for _, route := range userRoutes {
			handler := requireAuth(
				route.handler,
			)

			mux.Handle(
				route.method+" "+prefix+route.path,
				handler,
			)

			mux.Handle(
				route.method+" "+prefix+route.path+"/{$}",
				handler,
			)
		}
	}

	for _, prefix := range []string{"/api", "/api/v1"} {
		mux.Handle("GET "+prefix+"/users/options", requireAuth(http.HandlerFunc(h.GetUsers)))
		mux.Handle("GET "+prefix+"/users/options/{$}", requireAuth(http.HandlerFunc(h.GetUsers)))
		mux.Handle("GET "+prefix+"/tags", requireAuth(http.HandlerFunc(h.GetTags)))
		mux.Handle("GET "+prefix+"/tags/{$}", requireAuth(http.HandlerFunc(h.GetTags)))
		mux.Handle("POST "+prefix+"/tags", requireAuth(http.HandlerFunc(h.CreateTag)))
		mux.Handle("POST "+prefix+"/tags/{$}", requireAuth(http.HandlerFunc(h.CreateTag)))
	}

	pipelineRoutes := []struct {
		path    string
		handler http.HandlerFunc
	}{
		{"/api/pipelines", deps.PipelinesHandler.Get_Option},
		{"/api/v1/pipelines/options", deps.PipelinesHandler.Get_Option},
		{"/api/pipelines/{pipeline_id}/stages", deps.PipelinesHandler.Get_Stages},
		{"/api/v1/pipelines/{pipeline_id}/stages", deps.PipelinesHandler.Get_Stages},
	}
	for _, route := range pipelineRoutes {
		handler := requireAuth(route.handler)
		mux.Handle("GET "+route.path, handler)
		mux.Handle("GET "+route.path+"/{$}", handler)
	}
}
