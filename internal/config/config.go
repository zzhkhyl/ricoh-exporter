// Package config loads and validates the ricoh-exporter configuration.
package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Defaults applied by ApplyDefaults.
const (
	DefaultListen        = ":9109"
	DefaultSNMPPort      = 161
	DefaultSNMPTimeout   = 3 * time.Second
	DefaultRetries       = 1
	DefaultMaxConcurrent = 8
	DefaultScrapeTimeout = 10 * time.Second
	DefaultPJLPort       = 9100
	DefaultPJLTimeout    = 2 * time.Second
	DefaultCommunity     = "public"
)

// Duration is a time.Duration that unmarshals from YAML strings such as "3s".
type Duration struct {
	time.Duration
}

// UnmarshalYAML implements yaml.Unmarshaler.
func (d *Duration) UnmarshalYAML(node *yaml.Node) error {
	var s string
	if err := node.Decode(&s); err != nil {
		return fmt.Errorf("duration must be a string such as \"3s\"")
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", s, err)
	}
	d.Duration = v
	return nil
}

// MarshalYAML implements yaml.Marshaler.
func (d Duration) MarshalYAML() (any, error) {
	return d.Duration.String(), nil
}

// LogConfig controls logging output.
type LogConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// PJLConfig controls the optional PJL-over-9100 collection.
type PJLConfig struct {
	Enabled *bool    `yaml:"enabled"`
	Port    int      `yaml:"port"`
	Timeout Duration `yaml:"timeout"`
}

// TargetPJL overrides the global PJL settings for a single target.
type TargetPJL struct {
	Enabled *bool     `yaml:"enabled"`
	Port    *int      `yaml:"port"`
	Timeout *Duration `yaml:"timeout"`
}

// Target is a single printer managed by the exporter.
type Target struct {
	Name      string            `yaml:"name"`
	Address   string            `yaml:"address"`
	Port      uint16            `yaml:"port"`
	Version   string            `yaml:"version"`
	Community string            `yaml:"community"`
	Timeout   *Duration         `yaml:"timeout"`
	Retries   *int              `yaml:"retries"`
	Labels    map[string]string `yaml:"labels"`
	PJL       *TargetPJL        `yaml:"pjl"`

	// SNMP v3 fields are reserved for a future release. They are parsed but
	// rejected by Validate until v3 support lands.
	Username      string `yaml:"username"`
	SecurityLevel string `yaml:"security_level"`
	AuthProtocol  string `yaml:"auth_protocol"`
	AuthPassword  string `yaml:"auth_password"`
	PrivProtocol  string `yaml:"priv_protocol"`
	PrivPassword  string `yaml:"priv_password"`
}

// Config is the top-level configuration.
type Config struct {
	Listen              string    `yaml:"listen"`
	Timeout             Duration  `yaml:"timeout"`
	Retries             int       `yaml:"retries"`
	MaxConcurrent       int       `yaml:"max_concurrent"`
	ScrapeTimeout       Duration  `yaml:"scrape_timeout"`
	AllowUnknownTargets bool      `yaml:"allow_unknown_targets"`
	Log                 LogConfig `yaml:"log"`
	PJL                 PJLConfig `yaml:"pjl"`
	Targets             []Target  `yaml:"targets"`

	// SingleTarget is populated from the --target flag, never from YAML.
	SingleTarget *Target `yaml:"-"`
}

var envPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

var labelNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// reservedLabelNames are used by the exporter itself and cannot be overridden
// through targets[].labels.
var reservedLabelNames = map[string]struct{}{
	"target": {}, "stage": {}, "color": {}, "name": {}, "state": {},
	"model": {}, "serial": {}, "firmware": {}, "market": {}, "hostname": {},
	"message": {}, "index": {},
}

// expandEnv replaces ${VAR} placeholders with environment values. Referencing
// an unset variable is an error so that a missing secret never silently falls
// back to an empty community/password.
func expandEnv(src string) (string, error) {
	var missing []string
	out := envPattern.ReplaceAllStringFunc(src, func(m string) string {
		name := envPattern.FindStringSubmatch(m)[1]
		v, ok := os.LookupEnv(name)
		if !ok {
			missing = append(missing, name)
			return m
		}
		return v
	})
	if len(missing) > 0 {
		sort.Strings(missing)
		return "", fmt.Errorf("environment variable(s) not set: %s", strings.Join(missing, ", "))
	}
	return out, nil
}

// Load reads a YAML config file, expands ${ENV} placeholders in values, applies
// defaults and validates the result. Comments and mapping keys are never
// expanded, so documentation such as "${VAR}" in a comment is harmless.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config file: %w", err)
	}
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("parse config file %s: %w", path, err)
	}
	if err := expandNode(&root); err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	var cfg Config
	if err := root.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse config file %s: %w", path, err)
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// expandNode walks the YAML tree and expands ${VAR} only in scalar values.
func expandNode(n *yaml.Node) error {
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, child := range n.Content {
			if err := expandNode(child); err != nil {
				return err
			}
		}
	case yaml.MappingNode:
		// Content is [key, value, key, value, ...]; skip keys.
		for i := 1; i < len(n.Content); i += 2 {
			if err := expandNode(n.Content[i]); err != nil {
				return err
			}
		}
	case yaml.ScalarNode:
		if strings.Contains(n.Value, "${") {
			expanded, err := expandEnv(n.Value)
			if err != nil {
				return err
			}
			n.Value = expanded
		}
	}
	return nil
}

// ApplyDefaults fills in zero values.
func (c *Config) ApplyDefaults() {
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	if c.Timeout.Duration == 0 {
		c.Timeout.Duration = DefaultSNMPTimeout
	}
	if c.Retries == 0 {
		c.Retries = DefaultRetries
	}
	if c.MaxConcurrent <= 0 {
		c.MaxConcurrent = DefaultMaxConcurrent
	}
	if c.ScrapeTimeout.Duration == 0 {
		c.ScrapeTimeout.Duration = DefaultScrapeTimeout
	}
	if c.Log.Level == "" {
		c.Log.Level = "info"
	}
	if c.Log.Format == "" {
		c.Log.Format = "text"
	}
	if c.PJL.Enabled == nil {
		enabled := true
		c.PJL.Enabled = &enabled
	}
	if c.PJL.Port == 0 {
		c.PJL.Port = DefaultPJLPort
	}
	if c.PJL.Timeout.Duration == 0 {
		c.PJL.Timeout.Duration = DefaultPJLTimeout
	}
	for i := range c.Targets {
		applyTargetDefaults(&c.Targets[i])
	}
	if c.SingleTarget != nil {
		applyTargetDefaults(c.SingleTarget)
	}
}

func applyTargetDefaults(t *Target) {
	t.Name = strings.TrimSpace(t.Name)
	t.Address = strings.TrimSpace(t.Address)
	if t.Address == "" {
		t.Address = t.Name
	}
	if t.Version == "" {
		t.Version = "v2c"
	}
	switch strings.ToLower(t.Version) {
	case "2", "2c", "v2", "v2c":
		t.Version = "v2c"
	}
	if t.Port == 0 {
		t.Port = DefaultSNMPPort
	}
	if t.Community == "" {
		t.Community = DefaultCommunity
	}
}

// Validate checks the configuration and returns all problems at once.
func (c *Config) Validate() error {
	var errs []string
	if c.MaxConcurrent <= 0 {
		errs = append(errs, "max_concurrent must be > 0")
	}
	if c.Timeout.Duration <= 0 {
		errs = append(errs, "timeout must be > 0")
	}
	if c.ScrapeTimeout.Duration <= 0 {
		errs = append(errs, "scrape_timeout must be > 0")
	}
	switch strings.ToLower(c.Log.Format) {
	case "text", "json":
	default:
		errs = append(errs, fmt.Sprintf("log.format %q must be text or json", c.Log.Format))
	}

	seen := make(map[string]bool, len(c.Targets))
	for i := range c.Targets {
		t := &c.Targets[i]
		if t.Name == "" {
			errs = append(errs, fmt.Sprintf("targets[%d]: name is required", i))
			continue
		}
		if seen[t.Name] {
			errs = append(errs, fmt.Sprintf("targets[%d]: duplicate target name %q", i, t.Name))
		}
		seen[t.Name] = true
		if t.Address == "" {
			errs = append(errs, fmt.Sprintf("target %q: address is required", t.Name))
		} else if strings.Contains(t.Address, "://") {
			errs = append(errs, fmt.Sprintf("target %q: address must not contain a URL scheme", t.Name))
		}
		switch t.Version {
		case "v2c":
		case "v3":
			errs = append(errs, fmt.Sprintf("target %q: SNMP v3 is not implemented in this release, use v2c", t.Name))
		default:
			errs = append(errs, fmt.Sprintf("target %q: unsupported SNMP version %q", t.Name, t.Version))
		}
		labelKeys := make([]string, 0, len(t.Labels))
		for k := range t.Labels {
			labelKeys = append(labelKeys, k)
		}
		sort.Strings(labelKeys)
		for _, k := range labelKeys {
			if !labelNamePattern.MatchString(k) {
				errs = append(errs, fmt.Sprintf("target %q: invalid label name %q", t.Name, k))
				continue
			}
			if _, reserved := reservedLabelNames[k]; reserved {
				errs = append(errs, fmt.Sprintf("target %q: label name %q is reserved by the exporter", t.Name, k))
			}
		}
	}
	if c.SingleTarget != nil && c.SingleTarget.Address == "" {
		errs = append(errs, "--target address is empty")
	}
	if len(errs) > 0 {
		return errors.New("invalid configuration:\n  - " + strings.Join(errs, "\n  - "))
	}
	return nil
}

// Lookup resolves a target name (or, when allowed, an address) to a Target.
func (c *Config) Lookup(name string) (Target, bool) {
	if c.SingleTarget != nil && c.SingleTarget.Name == name {
		return *c.SingleTarget, true
	}
	for _, t := range c.Targets {
		if t.Name == name {
			return t, true
		}
	}
	if c.AllowUnknownTargets {
		return Target{
			Name:      name,
			Address:   name,
			Port:      DefaultSNMPPort,
			Version:   "v2c",
			Community: DefaultCommunity,
		}, true
	}
	return Target{}, false
}

// ParseTargets builds targets from a comma separated list of names/IPs.
func ParseTargets(list string) ([]Target, error) {
	var out []Target
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.Contains(item, "://") {
			return nil, fmt.Errorf("target %q must be a host or IP, not a URL", item)
		}
		name := item
		if ip := net.ParseIP(item); ip == nil && strings.Contains(item, ":") {
			if host, _, err := net.SplitHostPort(item); err == nil {
				name = host
			}
		}
		out = append(out, Target{Name: name, Address: name})
	}
	if len(out) == 0 {
		return nil, errors.New("--targets is empty")
	}
	return out, nil
}

// TargetTimeout returns the effective SNMP timeout for a target.
func (c *Config) TargetTimeout(t Target) time.Duration {
	if t.Timeout != nil && t.Timeout.Duration > 0 {
		return t.Timeout.Duration
	}
	return c.Timeout.Duration
}

// TargetRetries returns the effective SNMP retry count for a target.
func (c *Config) TargetRetries(t Target) int {
	if t.Retries != nil {
		return *t.Retries
	}
	return c.Retries
}

// TargetPJLEnabled reports whether PJL collection is active for a target.
func (c *Config) TargetPJLEnabled(t Target) bool {
	if t.PJL != nil && t.PJL.Enabled != nil {
		return *t.PJL.Enabled
	}
	return c.PJL.Enabled != nil && *c.PJL.Enabled
}

// TargetPJLPort returns the effective PJL port for a target.
func (c *Config) TargetPJLPort(t Target) int {
	if t.PJL != nil && t.PJL.Port != nil && *t.PJL.Port > 0 {
		return *t.PJL.Port
	}
	return c.PJL.Port
}

// TargetPJLTimeout returns the effective PJL timeout for a target.
func (c *Config) TargetPJLTimeout(t Target) time.Duration {
	if t.PJL != nil && t.PJL.Timeout != nil && t.PJL.Timeout.Duration > 0 {
		return t.PJL.Timeout.Duration
	}
	return c.PJL.Timeout.Duration
}
