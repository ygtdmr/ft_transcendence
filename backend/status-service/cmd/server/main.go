// Command server runs the Status Service: it polls every component of the stack
// and serves the public status page.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	sharedconfig "github.com/melmut-42/ft_transcendence/backend/shared/config"
	"github.com/melmut-42/ft_transcendence/backend/shared/lifecycle"
	"github.com/melmut-42/ft_transcendence/backend/shared/logging"

	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/backups"
	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/config"
	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/monitor"
	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/probe"
	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/web"
)

func main() {
	bootstrap, _ := logging.New(logging.Config{Service: config.ServiceName}, os.Stdout)
	slog.SetDefault(bootstrap)
	if err := run(); err != nil {
		// The error names variables only, never values.
		slog.Error("server_stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load(os.LookupEnv)
	if err != nil {
		return err
	}
	logger, err := logging.New(cfg.Logging, os.Stdout)
	if err != nil {
		return err
	}
	slog.SetDefault(logger)
	if cfg.Environment == sharedconfig.Production {
		gin.SetMode(gin.ReleaseMode)
	} else {
		gin.SetMode(gin.TestMode)
	}

	var scan monitor.BackupScanner
	if cfg.BackupDir != "" {
		scan = func(now time.Time) backups.Report { return backups.Scan(cfg.BackupDir, cfg.BackupMaxAge, now) }
	}
	mon := monitor.New(cfg.Targets, probe.New(cfg.ProbeTimeout), scan, nil)
	go mon.Run(ctx, cfg.PollInterval)

	server := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           web.NewRouter(mon, logger, nil),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	logger.InfoContext(ctx, "server_started", "port", cfg.Port, "targets", len(cfg.Targets), "backups", cfg.BackupDir != "")

	options := cfg.Lifecycle
	options.Logger = logger
	return lifecycle.Serve(ctx, server, options)
}
