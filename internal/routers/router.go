package routers

import (
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"FlexCRM-Backend/internal/auth"
	"FlexCRM-Backend/internal/billing"
	"FlexCRM-Backend/internal/clients"
	"FlexCRM-Backend/internal/deals"
	"FlexCRM-Backend/internal/general"
	"FlexCRM-Backend/internal/health"
	"FlexCRM-Backend/internal/middleware"
	"FlexCRM-Backend/internal/pipelines"
	"FlexCRM-Backend/internal/tasks"
	"FlexCRM-Backend/internal/token"
	"FlexCRM-Backend/internal/users"
)

type Dependencies struct {
	BillingHandler   *billing.Handler
	Pool             *pgxpool.Pool
	GeneralHandler   *general.Handler
	DealsHandler     *deals.Handler
	HealthHandler    *health.Handler
	AuthHandler      *auth.Handler
	ClientsHandler   *clients.Handler
	Tokenmanager     *token.TokenManager
	UsersHandler     *users.Handler
	PipelinesHandler *pipelines.Handler
}

func SetupRouter(mux *http.ServeMux, deps Dependencies) {
	authRequired := middleware.Auth(deps.Tokenmanager)
	protected := authRequired
	if deps.Pool != nil {
		billingHandler := deps.BillingHandler
		if billingHandler == nil {
			billingHandler = billing.NewHandler(billing.NewService(billing.NewRepository(deps.Pool)))
		}
		billingHandler.Register(mux, deps.Tokenmanager)
		protected = func(next http.Handler) http.Handler {
			return authRequired(middleware.Subscription(deps.Pool, next))
		}
	}

	crm := func(next http.Handler) http.Handler {
		return protected(middleware.RequireRoles(next, "ADMIN", "MANAGER"))
	}
	adminOnly := func(next http.Handler) http.Handler { return protected(middleware.RequireRoles(next, "ADMIN")) }

	if deps.Pool != nil {
		taskHandler := tasks.NewHandler(deps.Pool)
		for _, route := range []string{"GET /api/tasks", "POST /api/tasks", "GET /api/tasks/{id}", "PATCH /api/tasks/{id}", "DELETE /api/tasks/{id}"} {
			mux.Handle(route, protected(taskHandler))
			mux.Handle(route+"/{$}", protected(taskHandler))
		}
	}
	mux.Handle("GET /api/me", authRequired(http.HandlerFunc(deps.UsersHandler.Me)))
	mux.Handle("GET /api/me/{$}", authRequired(http.HandlerFunc(deps.UsersHandler.Me)))
	mux.Handle("PATCH /api/me", authRequired(http.HandlerFunc(deps.UsersHandler.Me)))
	mux.Handle("PATCH /api/me/{$}", authRequired(http.HandlerFunc(deps.UsersHandler.Me)))

	// Health
	mux.HandleFunc("GET /api/health", deps.HealthHandler.HealthCheck)
	mux.HandleFunc("GET /api/ready", deps.HealthHandler.Ready)
	mux.HandleFunc("GET /api/health/{$}", deps.HealthHandler.HealthCheck)

	// Auth
	for _, route := range []struct {
		path    string
		handler http.HandlerFunc
	}{
		{"/api/register", deps.AuthHandler.Register},
		{"/api/login", deps.AuthHandler.Login},
		{"/api/logout", deps.AuthHandler.LogOut},
		{"/api/refresh", deps.AuthHandler.Refresh},
	} {
		mux.HandleFunc("POST "+route.path, route.handler)
		mux.HandleFunc("POST "+route.path+"/{$}", route.handler)
	}

	for _, path := range []string{"/api/register/user", "/api/register/user/{$}"} {
		mux.Handle("POST "+path, adminOnly(http.HandlerFunc(deps.AuthHandler.RegisterUser)))
	}

	// Главная страница
	generalHandler := crm(http.HandlerFunc(deps.GeneralHandler.Get))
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
		handler := crm(route.handler)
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

	for _, route := range clientRoutes {
		handler := crm(route.handler)
		mux.Handle(route.method+" /api/clients"+route.path, handler)
		mux.Handle(route.method+" /api/clients"+route.path+"/{$}", handler)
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
			handler := crm(route.handler)
			if route.method != "GET" {
				handler = adminOnly(route.handler)
			}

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
		mux.Handle("GET "+prefix+"/users/options", crm(http.HandlerFunc(h.GetUsers)))
		mux.Handle("GET "+prefix+"/users/options/{$}", crm(http.HandlerFunc(h.GetUsers)))
		mux.Handle("GET "+prefix+"/tags", crm(http.HandlerFunc(h.GetTags)))
		mux.Handle("GET "+prefix+"/tags/{$}", crm(http.HandlerFunc(h.GetTags)))
		mux.Handle("POST "+prefix+"/tags", crm(http.HandlerFunc(h.CreateTag)))
		mux.Handle("POST "+prefix+"/tags/{$}", crm(http.HandlerFunc(h.CreateTag)))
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
		handler := crm(route.handler)
		mux.Handle("GET "+route.path, handler)
		mux.Handle("GET "+route.path+"/{$}", handler)
	}

	for _, prefix := range []string{"/api/pipelines", "/api/v1/pipelines"} {
		for _, route := range []struct {
			method, path string
			handler      http.HandlerFunc
		}{
			{"POST", "", deps.PipelinesHandler.WritePipeline},
			{"PATCH", "/{pipeline_id}", deps.PipelinesHandler.WritePipeline},
			{"DELETE", "/{pipeline_id}", deps.PipelinesHandler.WritePipeline},
			{"POST", "/{pipeline_id}/stages", deps.PipelinesHandler.WriteStage},
			{"PATCH", "/{pipeline_id}/stages/{stage_id}", deps.PipelinesHandler.WriteStage},
			{"DELETE", "/{pipeline_id}/stages/{stage_id}", deps.PipelinesHandler.WriteStage},
		} {
			pattern := route.method + " " + prefix + route.path
			handler := adminOnly(route.handler)
			mux.Handle(pattern, handler)
			mux.Handle(pattern+"/{$}", handler)
		}
	}
}
