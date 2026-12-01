package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExpandEnv(t *testing.T) {
	t.Setenv("RICOH_SNMP_AUTH_PASS", "s3cret")
	got, err := expandEnv("community: ${RICOH_SNMP_AUTH_PASS}")
	if err != nil {
		t.Fatalf("expandEnv: %v", err)
	}
	if got != "community: s3cret" {
		t.Fatalf("got %q", got)
	}

	if _, err := expandEnv("x: ${RICOH_MISSING_VAR}"); err == nil {
		t.Fatal("expected an error for an unset variable")
	}
}

func TestLoadAppliesDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "targets.yaml")
	content := `
targets:
  - name: mc2000-01
    address: 192.0.2.10
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Listen != DefaultListen {
		t.Errorf("listen = %q", cfg.Listen)
	}
	if !cfg.TargetPJLEnabled(cfg.Targets[0]) {
		t.Error("PJL should default to enabled")
	}
	tg := cfg.Targets[0]
	if tg.Version != "v2c" || tg.Port != 161 || tg.Community != "public" {
		t.Errorf("unexpected target defaults: %+v", tg)
	}
}

func TestLoadIgnoresPlaceholdersInComments(t *testing.T) {
	t.Setenv("RICOH_TEST_COMMUNITY", "secret")
	dir := t.TempDir()
	path := filepath.Join(dir, "targets.yaml")
	content := `
# placeholders like ${THIS_DOES_NOT_EXIST} in comments must be ignored
targets:
  - name: p1
    address: 192.0.2.1
    community: ${RICOH_TEST_COMMUNITY}
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Targets[0].Community; got != "secret" {
		t.Errorf("community = %q", got)
	}
}

func TestValidateRejectsDuplicateAndV3(t *testing.T) {
	cfg := &Config{
		Targets: []Target{
			{Name: "a", Address: "1.1.1.1", Version: "v3", Username: "u"},
			{Name: "a", Address: "1.1.1.2", Version: "v2c"},
		},
	}
	cfg.ApplyDefaults()
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected validation error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "duplicate") {
		t.Errorf("missing duplicate error: %s", msg)
	}
	if !strings.Contains(msg, "v3") {
		t.Errorf("missing v3 error: %s", msg)
	}
}

func TestValidateRejectsReservedLabels(t *testing.T) {
	cfg := &Config{Targets: []Target{{
		Name:    "a",
		Address: "1.1.1.1",
		Version: "v2c",
		Labels:  map[string]string{"target": "x"},
	}}}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("expected reserved label error, got %v", err)
	}

	cfg.Targets[0].Labels = map[string]string{"site": "site-a"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid label rejected: %v", err)
	}
}

func TestParseTargets(t *testing.T) {
	got, err := ParseTargets("192.0.2.10, mc2000-02 ,")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d targets", len(got))
	}
	if got[1].Name != "mc2000-02" || got[1].Address != "mc2000-02" {
		t.Errorf("unexpected target %+v", got[1])
	}
	if _, err := ParseTargets("http://printer"); err == nil {
		t.Error("expected URL to be rejected")
	}
}

func TestTargetOverrides(t *testing.T) {
	enabled := false
	port := 9101
	timeout := Duration{}
	timeout.Duration = 1e9 // 1s
	cfg := &Config{
		Timeout: Duration{Duration: 3e9},
		Retries: 2,
		PJL:     PJLConfig{Port: 9100},
	}
	tg := Target{PJL: &TargetPJL{Enabled: &enabled, Port: &port, Timeout: &timeout}}
	if cfg.TargetPJLEnabled(tg) {
		t.Error("target override should disable PJL")
	}
	if p := cfg.TargetPJLPort(tg); p != 9101 {
		t.Errorf("port = %d", p)
	}
	if d := cfg.TargetPJLTimeout(tg); d != 1e9 {
		t.Errorf("timeout = %v", d)
	}
}
