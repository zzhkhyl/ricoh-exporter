// Package server exposes the HTTP endpoints of ricoh-exporter.
package server

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/zzhkhyl/ricoh-exporter/internal/collector"
	"github.com/zzhkhyl/ricoh-exporter/internal/config"
	"github.com/zzhkhyl/ricoh-exporter/internal/version"
)

// MaxTargetParamLength bounds the target query parameter to avoid abuse.
const MaxTargetParamLength = 256

// Server holds the shared state of the exporter.
type Server struct {
	cfg    *config.Config
	logger *slog.Logger
	sem    chan struct{}

	selfRegistry  *prometheus.Registry
	probeRequests *prometheus.CounterVec
}

// New builds the HTTP server handler state.
func New(cfg *config.Config, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		cfg:    cfg,
		logger: logger,
		sem:    make(chan struct{}, cfg.MaxConcurrent),
	}

	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	buildInfo := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "ricoh_exporter_build_info",
		Help: "Build information of ricoh-exporter; the value is always 1.",
	}, []string{"version", "commit", "date"})
	buildInfo.WithLabelValues(version.Version, version.Commit, version.Date).Set(1)
	reg.MustRegister(buildInfo)

	s.probeRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "ricoh_exporter_probe_requests_total",
		Help: "Number of /probe requests by result.",
	}, []string{"result"})
	reg.MustRegister(s.probeRequests)

	if cfg.SingleTarget != nil {
		collector.New(cfg, *cfg.SingleTarget, logger) // fail fast on bad labels
	}

	s.selfRegistry = reg
	return s
}

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/probe", s.handleProbe)
	mux.HandleFunc("/metrics", s.handleMetrics)
	mux.HandleFunc("/-/healthy", s.handleHealthy)
	mux.HandleFunc("/-/ready", s.handleHealthy)
	mux.HandleFunc("/", s.handleIndex)
	return mux
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintf(w, "ricoh-exporter %s\n\n", version.Version)
	fmt.Fprint(w, "Endpoints:\n")
	fmt.Fprint(w, "  /probe?target=<name|ip>  probe one printer\n")
	fmt.Fprint(w, "  /metrics                 exporter self metrics (or device metrics in single-target mode)\n")
	fmt.Fprint(w, "  /-/healthy, /-/ready     health checks\n")
}

func (s *Server) handleProbe(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("target")
	if name == "" {
		s.probeRequests.WithLabelValues("bad_request").Inc()
		http.Error(w, "missing required query parameter: target", http.StatusBadRequest)
		return
	}
	if len(name) > MaxTargetParamLength {
		s.probeRequests.WithLabelValues("bad_request").Inc()
		http.Error(w, "target parameter too long", http.StatusBadRequest)
		return
	}
	target, ok := s.cfg.Lookup(name)
	if !ok {
		s.probeRequests.WithLabelValues("not_found").Inc()
		http.Error(w, fmt.Sprintf("unknown target %q (not present in configuration)", name), http.StatusBadRequest)
		return
	}
	s.probe(w, r, target)
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if s.cfg.SingleTarget != nil {
		s.probe(w, r, *s.cfg.SingleTarget)
		return
	}
	promhttp.HandlerFor(s.selfRegistry, promhttp.HandlerOpts{}).ServeHTTP(w, r)
}

// probe runs one scrape, bounding concurrency with a semaphore.
func (s *Server) probe(w http.ResponseWriter, r *http.Request, target config.Target) {
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-r.Context().Done():
		return
	}

	reg := prometheus.NewRegistry()
	reg.MustRegister(collector.New(s.cfg, target, s.logger))

	h := promhttp.HandlerFor(reg, promhttp.HandlerOpts{
		ErrorHandling: promhttp.ContinueOnError,
	})
	s.probeRequests.WithLabelValues("ok").Inc()
	h.ServeHTTP(w, r)
}

func (s *Server) handleHealthy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintln(w, "OK")
}
