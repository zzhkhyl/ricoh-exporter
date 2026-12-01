// Command ricoh-exporter exposes Prometheus metrics for RICOH printers over
// SNMP v2c, with optional PJL-over-9100 collection for page counters and panel
// messages.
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
	"strings"
	"syscall"
	"time"

	"github.com/zzhkhyl/ricoh-exporter/internal/config"
	"github.com/zzhkhyl/ricoh-exporter/internal/server"
	"github.com/zzhkhyl/ricoh-exporter/internal/version"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "ricoh-exporter: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("ricoh-exporter", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	var (
		configFile          = fs.String("config.file", "", "path to the YAML configuration file")
		singleTarget        = fs.String("target", "", "single-target mode: expose this address on /metrics")
		targetList          = fs.String("targets", "", "comma separated list of printer addresses for multi-target mode")
		listen              = fs.String("listen", "", "listen address (default :9109)")
		logLevel            = fs.String("log.level", "", "log level: debug, info, warn, error")
		logFormat           = fs.String("log.format", "", "log format: text or json")
		allowUnknownTargets = fs.Bool("allow-unknown-targets", false, "allow /probe?target=<anything>, bypassing the configuration whitelist")
		maxConcurrent       = fs.Int("max-concurrent", 0, "maximum concurrent probes")
		scrapeTimeout       = fs.Duration("scrape-timeout", 0, "overall timeout for one probe")
		showVersion         = fs.Bool("version", false, "print version and exit")
	)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		fmt.Printf("ricoh-exporter %s (commit %s, built %s)\n", version.Version, version.Commit, version.Date)
		return nil
	}

	cfg := &config.Config{}
	if *configFile != "" {
		loaded, err := config.Load(*configFile)
		if err != nil {
			return err
		}
		cfg = loaded
	}
	cfg.ApplyDefaults()

	if *listen != "" {
		cfg.Listen = *listen
	}
	if *logLevel != "" {
		cfg.Log.Level = *logLevel
	}
	if *logFormat != "" {
		cfg.Log.Format = *logFormat
	}
	if *maxConcurrent > 0 {
		cfg.MaxConcurrent = *maxConcurrent
	}
	if *scrapeTimeout > 0 {
		cfg.ScrapeTimeout.Duration = *scrapeTimeout
	}
	if *allowUnknownTargets {
		cfg.AllowUnknownTargets = true
	}
	if *targetList != "" {
		targets, err := config.ParseTargets(*targetList)
		if err != nil {
			return err
		}
		cfg.Targets = append(cfg.Targets, targets...)
	}
	if *singleTarget != "" {
		t := config.Target{Name: *singleTarget, Address: *singleTarget}
		cfg.SingleTarget = &t
		cfg.Targets = append(cfg.Targets, t)
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		return err
	}

	logger, err := newLogger(cfg.Log)
	if err != nil {
		return err
	}
	slog.SetDefault(logger)

	if cfg.SingleTarget == nil && len(cfg.Targets) == 0 && !cfg.AllowUnknownTargets {
		return errors.New("no targets configured: use --config.file, --targets or --allow-unknown-targets")
	}

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           server.New(cfg, logger).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting ricoh-exporter",
			"listen", cfg.Listen,
			"targets", len(cfg.Targets),
			"single_target", cfg.SingleTarget != nil,
			"pjl_enabled", cfg.PJL.Enabled != nil && *cfg.PJL.Enabled,
			"max_concurrent", cfg.MaxConcurrent,
			"version", version.Version,
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-errCh:
		return fmt.Errorf("http server: %w", err)
	case sig := <-stop:
		logger.Info("shutting down", "signal", sig.String())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	return nil
}

func newLogger(cfg config.LogConfig) (*slog.Logger, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(strings.ToLower(cfg.Level))); err != nil {
		return nil, fmt.Errorf("invalid log level %q: %w", cfg.Level, err)
	}
	opts := &slog.HandlerOptions{Level: level}
	switch strings.ToLower(cfg.Format) {
	case "json":
		return slog.New(slog.NewJSONHandler(os.Stderr, opts)), nil
	case "text":
		return slog.New(slog.NewTextHandler(os.Stderr, opts)), nil
	default:
		return nil, fmt.Errorf("invalid log format %q", cfg.Format)
	}
}
