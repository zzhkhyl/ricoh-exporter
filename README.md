# ricoh-exporter

[![CI](https://github.com/zzhkhyl/ricoh-exporter/actions/workflows/ci.yml/badge.svg)](https://github.com/zzhkhyl/ricoh-exporter/actions/workflows/ci.yml)

A Prometheus exporter for RICOH multifunction printers (tested on RICOH M C2000).
It reads consumable levels from the Ricoh private MIB over SNMP v2c and,
optionally, page counters and panel messages over PJL (TCP 9100).

## Why a dedicated exporter

- The device Web UI (Web Image Monitor) is unusable: every request answers with
  a 301 redirect to itself.
- The standard Printer-MIB reports supply levels as `-2` (unknown) on this
  model, so `snmp_exporter`'s `printer_mib` module cannot be used.
- Ricoh's private `ricohEngTonerTable` (`1.3.6.1.4.1.367.3.2.1.2.24.1.1`)
  does return real percentages.
- The mono/color/duplex page split is only available through `@PJL INFO
  PAGECOUNT`.

## Features

- Multi-target `/probe?target=<name>` mode and single-target `/metrics` mode.
- Toner level, toner state (`ok` / `low` / `empty` / `unknown`), presence, and
  waste cartridge presence.
- Page counters (total / mono / color / duplex) and the operation panel message
  from PJL.
- Read-only: never issues SNMP SET and never sends modifying PJL commands.
- Fail-safe: an unreachable device yields `ricoh_up 0` with a clear log line;
  a failing PJL probe does not affect SNMP metrics.
- Prometheus alerts and a ready-to-import Grafana dashboard.

## Quick start

### Binary

```bash
go build -o ricoh-exporter ./cmd/ricoh-exporter
./ricoh-exporter --config.file config.example.yaml
curl -s 'http://localhost:9109/probe?target=mc2000-01'
```

### Docker Compose (exporter + Prometheus)

```bash
cd deploy
RICOH_CONFIG=../config.example.yaml docker compose up -d --build
curl -s 'http://localhost:9109/probe?target=mc2000-01'
# Prometheus: http://localhost:9090
```

### Kubernetes

```bash
kubectl apply -f deploy/k8s/deployment.yaml
```

The manifest contains a `ConfigMap` (targets), a `Deployment` and a `Service`
in the `monitor` namespace. Prometheus scrapes the Service using
`deploy/prometheus.yml`; no ServiceMonitor is required.

The pod also carries `prometheus.io/scrape`, `prometheus.io/port`,
`prometheus.io/path` and `prometheus.io/param_target` annotations, so a
kube-prometheus-stack style `kubernetes-pods` job discovers it automatically
and probes the configured target via `/probe?target=mc2000-01`.

### Image

```bash
docker build -f deploy/Dockerfile -t ricoh-exporter .
docker run --rm -p 9109:9109 \
  -v "$PWD/config.example.yaml:/etc/ricoh-exporter/targets.yaml:ro" \
  ghcr.io/zzhkhyl/ricoh-exporter:latest \
  --config.file=/etc/ricoh-exporter/targets.yaml
```

Released images are published to `ghcr.io/zzhkhyl/ricoh-exporter` for
`linux/amd64` and `linux/arm64`.

## Configuration

See [`config.example.yaml`](config.example.yaml).

| Key | Default | Description |
|---|---|---|
| `listen` | `:9109` | HTTP listen address |
| `timeout` | `3s` | Per SNMP request timeout |
| `retries` | `1` | SNMP retries |
| `max_concurrent` | `8` | Max concurrent probes |
| `scrape_timeout` | `10s` | Overall budget for one probe |
| `pjl.enabled` | `true` | Enable PJL collection |
| `pjl.port` | `9100` | PJL port |
| `pjl.timeout` | `2s` | Per PJL command timeout |
| `allow_unknown_targets` | `false` | Allow probing addresses not listed in `targets` |
| `targets[].name` | — | Target identifier used in `?target=` and the `target` label |
| `targets[].address` | — | IP or hostname |
| `targets[].version` | `v2c` | SNMP version (`v2c` only for now) |
| `targets[].community` | `public` | SNMP community |
| `targets[].timeout` / `retries` | global | Per-target overrides |
| `targets[].labels` | — | Extra labels added to every device metric |
| `targets[].pjl.*` | global | Per-target PJL overrides |

`${VAR}` placeholders are expanded from the environment. Referencing an unset
variable is a startup error.

SNMP v3 fields are accepted by the schema but rejected at startup until v3 is
implemented.

### CLI flags

```
--config.file string        YAML configuration file
--target string             single-target mode: expose this address on /metrics
--targets string            comma separated addresses for multi-target mode
--listen string             listen address (default :9109)
--log.level string          debug | info | warn | error
--log.format string         text | json
--allow-unknown-targets     allow probing addresses outside the config
--max-concurrent int        maximum concurrent probes
--scrape-timeout duration   overall probe timeout
--version                   print version
```

## Endpoints

| Path | Description |
|---|---|
| `/probe?target=<name>` | Probe one printer (multi-target mode) |
| `/metrics` | Exporter self metrics, or device metrics in single-target mode |
| `/-/healthy` | Liveness |
| `/-/ready` | Readiness |

Only targets present in the configuration can be probed. This prevents the
exporter from being used as an internal port scanner. Use
`--allow-unknown-targets` to opt out.

## Metrics

All device metrics carry a `target` label plus any `labels` from the target
configuration.

| Metric | Type | Labels | Description |
|---|---|---|---|
| `ricoh_up` | gauge | target | SNMP probe succeeded (1/0) |
| `ricoh_scrape_duration_seconds` | gauge | target | Probe duration |
| `ricoh_scrape_errors_total` | counter | target, stage | Errors by stage (`snmp`, `supplies`, `waste`, `pjl`) |
| `ricoh_printer_info` | gauge=1 | target, model, serial, firmware, market, hostname | Device identity |
| `ricoh_toner_level_percent` | gauge | target, color, name | Level 0–100; `-1` when unknown |
| `ricoh_toner_state` | gauge=1 | target, color, state | `ok` / `low` / `empty` / `unknown` |
| `ricoh_toner_present` | gauge | target, color | Supply row present |
| `ricoh_waste_toner_present` | gauge | target | Waste cartridge row present |
| `ricoh_page_count_total` | counter | target | Total pages |
| `ricoh_page_count_mono_total` | counter | target | Monochrome pages (PJL) |
| `ricoh_page_count_color_total` | counter | target | Color pages (PJL) |
| `ricoh_page_count_duplex_total` | counter | target | Duplex pages (PJL) |
| `ricoh_device_status_code` | gauge | target | Raw status code (`2.13.3.0`, meaning unconfirmed) |
| `ricoh_device_counter_raw` | gauge | target, index | Raw counters `2.19.2.0` / `2.19.4.0` (experimental) |
| `ricoh_console_message` | gauge=1 | target, message | Panel message from PJL `DISPLAY` |
| `ricoh_device_online` | gauge | target | PJL `ONLINE` |
| `ricoh_pjl_up` | gauge | target | PJL probe succeeded (1/0) |

Exporter self metrics: `ricoh_exporter_build_info`,
`ricoh_exporter_probe_requests_total`, plus the standard `go_*` and
`process_*` collectors.

### Toner state rules

| Level | State |
|---|---|
| `0` or `<= -100` | `empty` |
| `1..20` | `low` |
| `> 20` | `ok` |
| `-1`, `-2`, `-3` | `unknown` |

Colors are read from the device at runtime (column `.2` of the toner table)
and normalized to `cyan` / `magenta` / `yellow` / `black`. Do not assume a
fixed index order.

## Prometheus

```yaml
scrape_configs:
  - job_name: ricoh
    metrics_path: /probe
    static_configs:
      - targets: [mc2000-01, mc2000-02]
    relabel_configs:
      - source_labels: [__address__]
        target_label: __param_target
      - source_labels: [__param_target]
        target_label: instance
      - target_label: __address__
        replacement: ricoh-exporter:9109
```

Alerts are in [`deploy/alerts.yml`](deploy/alerts.yml).

## Grafana

Import [`dashboards/ricoh-exporter.json`](dashboards/ricoh-exporter.json).
It provides a `$datasource` variable, `$job` and `$target` filters, toner
bar gauges, page counters, device info, panel messages and probe health.

## Development

```bash
make test          # unit tests
make vet
make build
make docker
```

Integration test against a real device:

```bash
RICOH_TARGET=192.0.2.10 RICOH_COMMUNITY=public \
  go test -tags=integration ./internal/ricoh -v
```

## Known limitations

- SNMP v2c only.
- The meaning of `2.13.3.0`, `2.19.2.0` and `2.19.4.0` is not confirmed; they
  are exported as raw values and must not drive alerts.
- The 17-row table under `2.19.5.1.9` is not collected.
- PJL is plaintext and unauthenticated, and shares TCP 9100 with print jobs.
  Collection is optional and never modifies device state.
- Some devices answer GETBULK incorrectly; the client falls back to GETNEXT.

## License

Apache-2.0. See [LICENSE](LICENSE).
