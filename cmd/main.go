package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	database "FlexCRM-Backend/db"
	"FlexCRM-Backend/internal/auth"
	"FlexCRM-Backend/internal/billing"
	"FlexCRM-Backend/internal/clients"
	"FlexCRM-Backend/internal/config"
	"FlexCRM-Backend/internal/deals"
	"FlexCRM-Backend/internal/general"
	"FlexCRM-Backend/internal/health"
	"FlexCRM-Backend/internal/metrics"
	"FlexCRM-Backend/internal/pipelines"
	"FlexCRM-Backend/internal/routers"
	"FlexCRM-Backend/internal/token"
	"FlexCRM-Backend/internal/users"

	"github.com/joho/godotenv"
)

func main() {
	appCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Загрузка переменных окружения
	if err := godotenv.Load(); err != nil {
		log.Println("config: error loading .env file, use base variables")
	}

	cfg := config.Load()

	// HTTP сервер
	mux := http.NewServeMux()
	handler, metricsHandler := metrics.New(mux)
	metricsMux := http.NewServeMux()
	metricsMux.Handle("GET /metrics", metricsHandler)
	metricsServer := &http.Server{
		Addr:              cfg.MetricsAddr,
		Handler:           metricsMux,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	server := &http.Server{
		Addr:              cfg.BaseURL,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// Подключение к PostgreSQL
	ctx, cancel := context.WithTimeout(
		context.Background(),
		10*time.Second,
	)
	defer cancel()

	dbConnect, err := database.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatal("database connection failed: ", err)
	}
	defer dbConnect.Close()

	log.Println("database connected")

	// JWT
	tokenManager := token.NewTokenManager(cfg.JWTSecret)

	// Health
	healthRepo := health.SaveRepoConn(dbConnect)
	healthService := health.NewService(healthRepo)
	healthHandler := health.NewHandler(healthService)

	// Clients
	clientsRepository := clients.NewRepository(dbConnect)
	clientsService := clients.NewService(clientsRepository)
	clientsHandler := clients.NewHandler(clientsService)

	// Auth
	authRepo := auth.SaveRepoConn(dbConnect)
	authService := auth.NewService(authRepo, tokenManager)
	authHandler := auth.NewHandler(authService)

	// Users
	usersRepository := users.NewRepository(dbConnect)
	usersService := users.NewService(usersRepository)
	usersHandler := users.NewHandler(usersService)

	// Pipelines
	pipelinesRepository := pipelines.NewRepository(dbConnect)
	pipelinesService := pipelines.NewService(pipelinesRepository)
	pipelinesHandler := pipelines.NewHandler(pipelinesService)

	// Главная страница
	generalRepository := general.NewRepository(dbConnect)
	generalService := general.NewService(generalRepository)
	generalHandler := general.NewHandler(generalService)

	// Сделки
	dealsRepository := deals.NewRepository(dbConnect)
	dealsService := deals.NewService(dealsRepository)
	dealsHandler := deals.NewHandler(dealsService)

	// Регистрация маршрутов
	billingService := billing.NewService(billing.NewRepository(dbConnect))
	go billingService.Run(appCtx)
	routers.SetupRouter(mux, routers.Dependencies{
		BillingHandler:   billing.NewHandler(billingService),
		Pool:             dbConnect,
		GeneralHandler:   generalHandler,
		DealsHandler:     dealsHandler,
		HealthHandler:    healthHandler,
		AuthHandler:      authHandler,
		ClientsHandler:   clientsHandler,
		UsersHandler:     usersHandler,
		PipelinesHandler: pipelinesHandler,
		Tokenmanager:     tokenManager,
	})

	log.Println("server starting on ", cfg.BaseURL)
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-appCtx.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			log.Println("server shutdown: ", err)
			server.Close()
		}
		if err := metricsServer.Shutdown(ctx); err != nil {
			log.Println("metrics shutdown: ", err)
			metricsServer.Close()
		}
	}()
	go func() {
		if err := metricsServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Println("metrics server: ", err)
			stop()
		}
	}()

	// Запуск сервера
	if err := server.ListenAndServe(); err != nil &&
		err != http.ErrServerClosed {
		log.Fatal("server error: ", err)
	}
	<-shutdownDone
}
