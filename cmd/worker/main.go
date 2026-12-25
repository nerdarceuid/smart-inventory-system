package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/nerdarceuid/smart-inventory-system/internal/config"
	"github.com/nerdarceuid/smart-inventory-system/internal/platform"
	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
	"github.com/nerdarceuid/smart-inventory-system/internal/worker"
)

func main() {
	if err := run(); err != nil {
		slog.Error("worker exited with error", slog.Any("error", err))
		os.Exit(1)
	}
}

func run() error {
	runForecastNow := flag.Bool("run-forecast-now", false, "Run a single 30-day burn-rate forecast evaluation immediately and exit")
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

	rdb, err := platform.OpenValkey(rootCtx, cfg.ValkeyAddr, cfg.ValkeyPassword, cfg.ValkeyDB)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := rdb.Close(); closeErr != nil {
			logger.Warn("close valkey client", slog.Any("error", closeErr))
		}
	}()

	redisOpt := worker.RedisConnOpt(cfg)
	asynqClient := worker.NewAsynqClient(redisOpt)
	defer func() {
		if closeErr := asynqClient.Close(); closeErr != nil {
			logger.Warn("close asynq client", slog.Any("error", closeErr))
		}
	}()

	queries := store.New(db)
	txRunner := service.NewSQLTxRunner(db)
	eventBus := service.NewValkeyEventBus(rdb, logger)

	forecastSvc := service.NewForecastService(
		queries,
		txRunner,
		asynqClient,
		service.ForecastConfig{
			WindowDays:          cfg.ForecastWindowDays,
			DeadStockWindowDays: cfg.DeadStockWindowDays,
			NotifyMaxAge:        cfg.AlertNotifyMaxAge,
		},
		logger,
	)
	forecastSvc.SetEventPublisher(eventBus)

	if *runForecastNow {
		summary, evalErr := forecastSvc.EvaluateAllProducts(rootCtx)
		if evalErr != nil {
			return evalErr
		}
		logger.Info("one-shot forecast completed",
			slog.Int("evaluated_products", summary.EvaluatedProducts),
			slog.Int("alerts_created", summary.AlertsCreated),
			slog.Int("alerts_deduplicated", summary.AlertsDeduplicated),
			slog.Int("notifications_enqueued", summary.NotificationsEnqueued),
		)
		return nil
	}

	notificationSvc := service.NewNotificationService(
		queries,
		service.NotificationConfig{
			AppBaseURL:    cfg.AppBaseURL,
			SMTPHost:      cfg.AlertSMTPHost,
			SMTPPort:      cfg.AlertSMTPPort,
			SMTPUsername:  cfg.AlertSMTPUsername,
			SMTPPassword:  cfg.AlertSMTPPassword,
			EmailFrom:     cfg.AlertEmailFrom,
			EmailTo:       cfg.AlertEmailRecipients(),
			WebhookURL:    cfg.AlertWebhookURL,
			WebhookSecret: cfg.AlertWebhookSecret,
		},
		logger,
	)
	notificationSvc.SetEventPublisher(eventBus)

	exportSvc := service.NewExportService(queries, asynqClient, cfg.ExportRetentionTTL, logger)
	taskHandler := worker.NewHandler(forecastSvc, notificationSvc, exportSvc, logger)

	srv := worker.NewServer(redisOpt, cfg, logger)
	scheduler, err := worker.NewScheduler(redisOpt, cfg, logger)
	if err != nil {
		return err
	}

	errCh := make(chan error, 2)

	go func() {
		logger.Info("asynq worker server starting",
			slog.Int("concurrency", cfg.WorkerConcurrency),
			slog.String("env", cfg.AppEnv),
		)
		if runErr := srv.Run(taskHandler.Mux()); runErr != nil {
			errCh <- fmt.Errorf("asynq server: %w", runErr)
			return
		}
		errCh <- nil
	}()

	go func() {
		logger.Info("asynq cron scheduler starting",
			slog.String("forecast_cron", cfg.ForecastCronSpec),
		)
		if runErr := scheduler.Run(); runErr != nil {
			errCh <- fmt.Errorf("asynq scheduler: %w", runErr)
			return
		}
		errCh <- nil
	}()

	select {
	case <-rootCtx.Done():
		logger.Info("worker shutdown signal received")
		scheduler.Shutdown()
		srv.Shutdown()
		firstErr := <-errCh
		secondErr := <-errCh
		if firstErr != nil {
			return firstErr
		}
		return secondErr
	case runErr := <-errCh:
		scheduler.Shutdown()
		srv.Shutdown()
		secondErr := <-errCh
		return errors.Join(runErr, secondErr)
	}
}
