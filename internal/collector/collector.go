// Package collector implements the Prometheus collector for a single printer.
package collector

import (
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/zzhkhyl/ricoh-exporter/internal/config"
	"github.com/zzhkhyl/ricoh-exporter/internal/ricoh"
)

const namespace = "ricoh"

// Error stages used by ricoh_scrape_errors_total.
const (
	stageSNMP     = "snmp"
	stageSupplies = "supplies"
	stageWaste    = "waste"
	stagePJL      = "pjl"
)

var errorStages = []string{stageSNMP, stageSupplies, stageWaste, stagePJL}

var (
	errorMu     sync.Mutex
	errorTotals = map[string]uint64{}
)

func incError(target, stage string) {
	errorMu.Lock()
	errorTotals[target+"\x00"+stage]++
	errorMu.Unlock()
}

func errorTotal(target, stage string) uint64 {
	errorMu.Lock()
	defer errorMu.Unlock()
	return errorTotals[target+"\x00"+stage]
}

// Collector probes one target and exposes its metrics. A new Collector is
// created per /probe request and registered in a private registry.
type Collector struct {
	cfg    *config.Config
	target config.Target
	logger *slog.Logger

	labelNames  []string
	labelValues []string

	dUp           *prometheus.Desc
	dDuration     *prometheus.Desc
	dErrors       *prometheus.Desc
	dInfo         *prometheus.Desc
	dTonerLevel   *prometheus.Desc
	dTonerState   *prometheus.Desc
	dTonerPresent *prometheus.Desc
	dWaste        *prometheus.Desc
	dPageTotal    *prometheus.Desc
	dPageMono     *prometheus.Desc
	dPageColor    *prometheus.Desc
	dPageDuplex   *prometheus.Desc
	dStatus       *prometheus.Desc
	dCounterRaw   *prometheus.Desc
	dConsole      *prometheus.Desc
	dPJLUp        *prometheus.Desc
	dOnline       *prometheus.Desc
}

// New builds a collector for one target.
func New(cfg *config.Config, target config.Target, logger *slog.Logger) *Collector {
	c := &Collector{cfg: cfg, target: target, logger: logger}
	if logger == nil {
		c.logger = slog.Default()
	}

	keys := make([]string, 0, len(target.Labels))
	for k := range target.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	c.labelNames = keys
	c.labelValues = make([]string, 0, len(keys))
	for _, k := range keys {
		c.labelValues = append(c.labelValues, target.Labels[k])
	}

	c.dUp = c.desc("up", "Whether the SNMP probe of the printer succeeded (1) or not (0).")
	c.dDuration = c.desc("scrape_duration_seconds", "Duration of the probe in seconds.")
	c.dErrors = c.desc("scrape_errors_total", "Number of scrape errors by stage.", "stage")
	c.dInfo = c.desc("printer_info", "Static printer information; the value is always 1.",
		"model", "serial", "firmware", "market", "hostname")
	c.dTonerLevel = c.desc("toner_level_percent", "Toner level in percent. -1 means unknown.", "color", "name")
	c.dTonerState = c.desc("toner_state", "Toner state; 1 for the current state, absent otherwise.", "color", "state")
	c.dTonerPresent = c.desc("toner_present", "Whether the supply row is present (1) or not (0).", "color")
	c.dWaste = c.desc("waste_toner_present", "Whether a waste toner cartridge row is present (1) or not (0).")
	c.dPageTotal = c.desc("page_count_total", "Total printed pages.")
	c.dPageMono = c.desc("page_count_mono_total", "Total monochrome pages (PJL).")
	c.dPageColor = c.desc("page_count_color_total", "Total color pages (PJL).")
	c.dPageDuplex = c.desc("page_count_duplex_total", "Total duplex pages (PJL).")
	c.dStatus = c.desc("device_status_code", "Raw device status code from the Ricoh private MIB (meaning unconfirmed).")
	c.dCounterRaw = c.desc("device_counter_raw", "Raw, undecoded device counter from the Ricoh private MIB.", "index")
	c.dConsole = c.desc("console_message", "Operation panel message reported by PJL; the value is always 1.", "message")
	c.dPJLUp = c.desc("pjl_up", "Whether the optional PJL probe succeeded (1) or not (0).")
	c.dOnline = c.desc("device_online", "Whether PJL reports the device as online (1) or not (0).")
	return c
}

func (c *Collector) desc(name, help string, extra ...string) *prometheus.Desc {
	labels := make([]string, 0, 1+len(c.labelNames)+len(extra))
	labels = append(labels, "target")
	labels = append(labels, c.labelNames...)
	labels = append(labels, extra...)
	return prometheus.NewDesc(namespace+"_"+name, help, labels, nil)
}

func (c *Collector) metric(d *prometheus.Desc, vt prometheus.ValueType, v float64, extra ...string) prometheus.Metric {
	vals := make([]string, 0, 1+len(c.labelValues)+len(extra))
	vals = append(vals, c.target.Name)
	vals = append(vals, c.labelValues...)
	vals = append(vals, extra...)
	for i := range vals {
		// Device strings (panel messages, supply names, sysDescr) are not
		// guaranteed to be valid UTF-8; Prometheus rejects such labels.
		vals[i] = strings.ToValidUTF8(vals[i], "?")
	}
	m, err := prometheus.NewConstMetric(d, vt, v, vals...)
	if err != nil {
		c.logger.Error("build metric", "metric", d.String(), "error", err)
		return nil
	}
	return m
}

func send(ch chan<- prometheus.Metric, m prometheus.Metric) {
	if m != nil {
		ch <- m
	}
}

// Describe is intentionally empty: the collector is unchecked because metric
// labels depend on per-target configuration.
func (c *Collector) Describe(chan<- *prometheus.Desc) {}

// Collect runs the probe and emits metrics. Every stage shares one deadline
// (scrape_timeout) so an unreachable device cannot hold a probe open for the
// sum of all per-stage timeouts.
func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	start := time.Now()
	deadline := start.Add(c.cfg.ScrapeTimeout.Duration)

	newClient := func() (*ricoh.Client, bool) {
		remaining := time.Until(deadline)
		if remaining < 200*time.Millisecond {
			return nil, false
		}
		timeout := c.cfg.TargetTimeout(c.target)
		// gosnmp applies the timeout per attempt, so retries multiply it.
		budget := remaining / time.Duration(c.cfg.TargetRetries(c.target)+1)
		if budget < timeout {
			timeout = budget
		}
		if timeout <= 0 {
			return nil, false
		}
		return &ricoh.Client{
			Address:   c.target.Address,
			Port:      c.target.Port,
			Community: c.target.Community,
			Timeout:   timeout,
			Retries:   c.cfg.TargetRetries(c.target),
			Logger:    c.logger,
		}, true
	}

	client, ok := newClient()
	if !ok {
		incError(c.target.Name, stageSNMP)
		c.logger.Warn("snmp probe skipped: scrape budget exhausted", "target", c.target.Name)
		send(ch, c.metric(c.dUp, prometheus.GaugeValue, 0))
		send(ch, c.metric(c.dDuration, prometheus.GaugeValue, time.Since(start).Seconds()))
		c.emitErrors(ch)
		return
	}

	stageStart := time.Now()
	device, err := client.Device()
	c.logger.Debug("stage finished", "target", c.target.Name, "stage", "device", "duration", time.Since(stageStart).Round(time.Millisecond))
	if err != nil {
		incError(c.target.Name, stageSNMP)
		c.logger.Warn("snmp probe failed", "target", c.target.Name, "address", c.target.Address, "error", err)
		send(ch, c.metric(c.dUp, prometheus.GaugeValue, 0))
		send(ch, c.metric(c.dDuration, prometheus.GaugeValue, time.Since(start).Seconds()))
		c.emitErrors(ch)
		return
	}
	send(ch, c.metric(c.dUp, prometheus.GaugeValue, 1))

	c.emitDevice(ch, device)

	if sc, ok := newClient(); ok {
		stageStart = time.Now()
		supplies, serr := sc.Supplies()
		c.logger.Debug("stage finished", "target", c.target.Name, "stage", "supplies", "duration", time.Since(stageStart).Round(time.Millisecond))
		if serr != nil {
			incError(c.target.Name, stageSupplies)
			c.logger.Warn("supplies probe failed", "target", c.target.Name, "error", serr)
		} else {
			c.emitSupplies(ch, supplies)
		}
	} else {
		incError(c.target.Name, stageSupplies)
		c.logger.Warn("supplies probe skipped: scrape budget exhausted", "target", c.target.Name)
	}

	if wc, ok := newClient(); ok {
		wasteStart := time.Now()
		present, wasteErr := wc.WasteTonerPresent()
		c.logger.Debug("stage finished", "target", c.target.Name, "stage", "waste", "duration", time.Since(wasteStart).Round(time.Millisecond))
		if wasteErr != nil {
			incError(c.target.Name, stageWaste)
			c.logger.Warn("waste toner probe failed", "target", c.target.Name, "error", wasteErr)
		} else {
			presentVal := 0.0
			if present {
				presentVal = 1
			}
			send(ch, c.metric(c.dWaste, prometheus.GaugeValue, presentVal))
		}
	} else {
		incError(c.target.Name, stageWaste)
		c.logger.Warn("waste toner probe skipped: scrape budget exhausted", "target", c.target.Name)
	}

	pageCounts := c.collectPJL(ch, deadline)
	c.emitPageCounts(ch, device, pageCounts)

	send(ch, c.metric(c.dDuration, prometheus.GaugeValue, time.Since(start).Seconds()))
	c.emitErrors(ch)
}

func (c *Collector) emitDevice(ch chan<- prometheus.Metric, d *ricoh.Device) {
	if d.Model != "" || d.Serial != "" || d.SysName != "" {
		send(ch, c.metric(c.dInfo, prometheus.GaugeValue, 1,
			d.Model, d.Serial, d.Firmware, d.Market, d.SysName))
	}
	if d.StatusCode != nil {
		send(ch, c.metric(c.dStatus, prometheus.GaugeValue, float64(*d.StatusCode)))
	}
	if d.Counter2 != nil {
		send(ch, c.metric(c.dCounterRaw, prometheus.GaugeValue, float64(*d.Counter2), "2"))
	}
	if d.Counter4 != nil {
		send(ch, c.metric(c.dCounterRaw, prometheus.GaugeValue, float64(*d.Counter4), "4"))
	}
}

func (c *Collector) emitSupplies(ch chan<- prometheus.Metric, supplies []ricoh.Supply) {
	for _, s := range supplies {
		if s.Color == "" || s.Color == "waste" {
			continue
		}
		level := -1.0
		if s.HasLevel && s.Level >= 0 {
			level = float64(s.Level)
		}
		send(ch, c.metric(c.dTonerLevel, prometheus.GaugeValue, level, s.Color, s.Name))
		send(ch, c.metric(c.dTonerPresent, prometheus.GaugeValue, 1, s.Color))
		send(ch, c.metric(c.dTonerState, prometheus.GaugeValue, 1, s.Color, string(s.State)))
	}
	if len(supplies) == 0 {
		c.logger.Warn("toner table returned no rows", "target", c.target.Name)
	}
}

// collectPJL queries PJL when enabled and emits PJL-derived metrics. It returns
// the page counts (nil when PJL is disabled or failed).
func (c *Collector) collectPJL(ch chan<- prometheus.Metric, deadline time.Time) *ricoh.PJLPageCount {
	if !c.cfg.TargetPJLEnabled(c.target) {
		return nil
	}
	remaining := time.Until(deadline)
	if remaining < 200*time.Millisecond {
		incError(c.target.Name, stagePJL)
		c.logger.Warn("pjl probe skipped: scrape budget exhausted", "target", c.target.Name)
		send(ch, c.metric(c.dPJLUp, prometheus.GaugeValue, 0))
		return nil
	}
	timeout := c.cfg.TargetPJLTimeout(c.target)
	// Two sequential queries share the remaining budget.
	if half := remaining / 2; half < timeout {
		timeout = half
	}
	pjl := &ricoh.PJLClient{
		Address: c.target.Address,
		Port:    c.cfg.TargetPJLPort(c.target),
		Timeout: timeout,
	}

	// Reuse one connection for both queries; opening a new PJL session per
	// command makes this device answer much more slowly.
	sess, openErr := pjl.Open()
	if openErr != nil {
		incError(c.target.Name, stagePJL)
		c.logger.Warn("pjl connect failed", "target", c.target.Name, "error", openErr)
		send(ch, c.metric(c.dPJLUp, prometheus.GaugeValue, 0))
		return nil
	}
	defer sess.Close()

	up := 1.0
	statusStart := time.Now()
	st, statusErr := sess.Status()
	c.logger.Debug("stage finished", "target", c.target.Name, "stage", "pjl_status", "duration", time.Since(statusStart).Round(time.Millisecond))
	if statusErr != nil {
		up = 0
		incError(c.target.Name, stagePJL)
		c.logger.Warn("pjl status failed", "target", c.target.Name, "error", statusErr)
	} else {
		if st.Display != "" {
			send(ch, c.metric(c.dConsole, prometheus.GaugeValue, 1, st.Display))
		}
		if st.Online != nil {
			online := 0.0
			if *st.Online {
				online = 1
			}
			send(ch, c.metric(c.dOnline, prometheus.GaugeValue, online))
		}
	}

	pageStart := time.Now()
	pc, pageErr := sess.PageCount()
	c.logger.Debug("stage finished", "target", c.target.Name, "stage", "pjl_pagecount", "duration", time.Since(pageStart).Round(time.Millisecond))
	if pageErr != nil {
		up = 0
		incError(c.target.Name, stagePJL)
		c.logger.Warn("pjl pagecount failed", "target", c.target.Name, "error", pageErr)
		pc = nil
	}

	send(ch, c.metric(c.dPJLUp, prometheus.GaugeValue, up))
	return pc
}

func (c *Collector) emitPageCounts(ch chan<- prometheus.Metric, d *ricoh.Device, pc *ricoh.PJLPageCount) {
	// PJL is the only confirmed source for the mono/color/duplex split and is
	// preferred for the total as well; fall back to SNMP when PJL is disabled.
	var total *int64
	if pc != nil {
		total = pc.Total
	}
	if total == nil {
		total = d.PageTotal
	}
	if total != nil {
		send(ch, c.metric(c.dPageTotal, prometheus.CounterValue, float64(*total)))
	}
	if pc == nil {
		return
	}
	if pc.Mono != nil {
		send(ch, c.metric(c.dPageMono, prometheus.CounterValue, float64(*pc.Mono)))
	}
	if pc.Color != nil {
		send(ch, c.metric(c.dPageColor, prometheus.CounterValue, float64(*pc.Color)))
	}
	if pc.Duplex != nil {
		send(ch, c.metric(c.dPageDuplex, prometheus.CounterValue, float64(*pc.Duplex)))
	}
}

func (c *Collector) emitErrors(ch chan<- prometheus.Metric) {
	for _, stage := range errorStages {
		send(ch, c.metric(c.dErrors, prometheus.CounterValue, float64(errorTotal(c.target.Name, stage)), stage))
	}
}
