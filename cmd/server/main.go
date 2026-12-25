package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/redis/go-redis/v9"

	"github.com/nerdarceuid/smart-inventory-system/internal/config"
	"github.com/nerdarceuid/smart-inventory-system/internal/handler"
	"github.com/nerdarceuid/smart-inventory-system/internal/middleware"
	"github.com/nerdarceuid/smart-inventory-system/internal/platform"
	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
	"github.com/nerdarceuid/smart-inventory-system/internal/worker"
)

type redisPinger struct {
	client *redis.Client
}

func (p redisPinger) PingErr(ctx context.Context) error {
	return p.client.Ping(ctx).Err()
}

func main() {
	if err := run(); err != nil {
		slog.Error("server exited with error", slog.Any("error", err))
		os.Exit(1)
	}
}

func run() error {
	seedAdmin := flag.Bool("seed-admin", false, "Create an initial ADMIN account using SEED_ADMIN_EMAIL/SEED_ADMIN_PASSWORD (or --seed-email/--seed-password) and exit")
	seedEmail := flag.String("seed-email", "", "Email for --seed-admin (overrides SEED_ADMIN_EMAIL)")
	seedPassword := flag.String("seed-password", "", "Password for --seed-admin (overrides SEED_ADMIN_PASSWORD)")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := platform.NewLogger(cfg.AppEnv, cfg.LogLevel)
	slog.SetDefault(logger)

	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := platform.OpenMySQL(rootCtx, cfg.MySQLDSN())
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			logger.Warn("close mysql pool", slog.Any("error", closeErr))
		}
	}()

	queries := store.New(db)
	validate := validator.New()

	if *seedAdmin {
		email := *seedEmail
		if email == "" {
			email = os.Getenv("SEED_ADMIN_EMAIL")
		}
		password := *seedPassword
		if password == "" {
			password = os.Getenv("SEED_ADMIN_PASSWORD")
		}
		if email == "" || password == "" {
			return fmt.Errorf("--seed-admin requires email and password via flags or SEED_ADMIN_EMAIL / SEED_ADMIN_PASSWORD")
		}

		authSvc := service.NewAuthService(queries, nil, validate, logger)
		created, seedErr := authSvc.SeedAdmin(rootCtx, email, password)
		if seedErr != nil {
			return seedErr
		}
		if created {
			logger.Info("seeded initial admin user", slog.String("email", email))
		} else {
			logger.Info("admin user already exists; skipping seed", slog.String("email", email))
		}
		return nil
	}

	rdb, err := platform.OpenValkey(rootCtx, cfg.ValkeyAddr, cfg.ValkeyPassword, cfg.ValkeyDB)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := rdb.Close(); closeErr != nil {
			logger.Warn("close valkey client", slog.Any("error", closeErr))
		}
	}()

	eventBus := service.NewValkeyEventBus(rdb, logger)
	go eventBus.Run(rootCtx)

	asynqClient := worker.NewAsynqClient(worker.RedisConnOpt(cfg))
	defer func() {
		if closeErr := asynqClient.Close(); closeErr != nil {
			logger.Warn("close asynq client", slog.Any("error", closeErr))
		}
	}()

	sessions := service.NewValkeySessionStore(rdb, cfg.SessionIdleTTL, cfg.SessionMaxTTL)
	txRunner := service.NewSQLTxRunner(db)
	authSvc := service.NewAuthService(queries, sessions, validate, logger)
	userSvc := service.NewUserService(queries, txRunner, sessions, validate, logger)
	supplierSvc := service.NewSupplierService(queries, validate, logger)
	locationSvc := service.NewLocationService(queries, validate, logger)
	productSvc := service.NewProductService(queries, validate, logger)
	productSvc.SetEventPublisher(eventBus)
	stockSvc := service.NewStockService(queries, txRunner, validate, logger)
	stockSvc.SetEventPublisher(eventBus)
	alertSvc := service.NewAlertService(queries, logger)
	alertSvc.SetEventPublisher(eventBus)
	dashboardSvc := service.NewDashboardService(queries, cfg.ForecastWindowDays)
	exportSvc := service.NewExportService(queries, asynqClient, cfg.ExportRetentionTTL, logger)
	limiter := middleware.NewLoginRateLimiter(rdb)
	exportLimiter := middleware.NewExportRateLimiter(rdb)

	healthHandler := handler.NewHealthHandler(db, redisPinger{client: rdb}, logger)
	homeHandler := handler.NewHomeHandler(cfg.AppEnv, healthHandler, dashboardSvc, logger)
	authHandler := handler.NewAuthHandler(authSvc, limiter, cfg.SessionMaxTTL, cfg.CookieSecure, cfg.TrustProxyHeaders, logger)
	userHandler := handler.NewUserHandler(userSvc, logger)
	productHandler := handler.NewProductHandler(productSvc, supplierSvc, locationSvc, logger)
	supplierHandler := handler.NewSupplierHandler(supplierSvc, logger)
	locationHandler := handler.NewLocationHandler(locationSvc, logger)
	stockHandler := handler.NewStockHandler(stockSvc, productSvc, logger)
	alertHandler := handler.NewAlertHandler(alertSvc, logger)
	eventsHandler := handler.NewEventsHandler(eventBus, productSvc, stockSvc, authSvc, logger)
	exportHandler := handler.NewExportHandler(exportSvc, exportLimiter, logger)

	router := handler.NewRouter(handler.RouterConfig{
		Logger:       logger,
		StaticDir:    "static",
		CSRFAuthKey:  []byte(cfg.CSRFAuthKey),
		CookieSecure: cfg.CookieSecure,
		AuthVerifier: authSvc,
		Health:       healthHandler,
		Home:         homeHandler,
		Auth:         authHandler,
		Users:        userHandler,
		Products:     productHandler,
		Suppliers:    supplierHandler,
		Locations:    locationHandler,
		Stock:        stockHandler,
		Alerts:       alertHandler,
		Events:       eventsHandler,
		Exports:      exportHandler,
	})

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("http server listening",
			slog.String("addr", cfg.HTTPAddr),
			slog.String("env", cfg.AppEnv),
		)
		if serveErr := srv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
			return
		}
		errCh <- nil
	}()

	select {
	case <-rootCtx.Done():
		logger.Info("shutdown signal received")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if shutdownErr := srv.Shutdown(shutdownCtx); shutdownErr != nil {
			return shutdownErr
		}
		return <-errCh
	case serveErr := <-errCh:
		return serveErr
	}
}
