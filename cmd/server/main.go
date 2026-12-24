package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/nerdarceuid/smart-inventory-system/internal/config"
	"github.com/nerdarceuid/smart-inventory-system/internal/handler"
	"github.com/nerdarceuid/smart-inventory-system/internal/platform"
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

	healthHandler := handler.NewHealthHandler(db, redisPinger{client: rdb}, logger)
	homeHandler := handler.NewHomeHandler(cfg.AppEnv, healthHandler, logger)
	router := handler.NewRouter(logger, "static", healthHandler, homeHandler)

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
