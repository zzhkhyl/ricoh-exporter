//go:build integration

package ricoh

import (
	"os"
	"testing"
	"time"
)

// Run with:
//
//	RICOH_TARGET=192.0.2.10 RICOH_COMMUNITY=public go test -tags=integration ./internal/ricoh -v
//
// Values change over time; assertions only check structure, never fixed
// numbers.
func TestIntegrationDevice(t *testing.T) {
	target := os.Getenv("RICOH_TARGET")
	if target == "" {
		t.Skip("RICOH_TARGET is not set")
	}
	c := &Client{
		Address:   target,
		Community: envOr("RICOH_COMMUNITY", "public"),
		Timeout:   3 * time.Second,
		Retries:   1,
	}

	device, err := c.Device()
	if err != nil {
		t.Fatalf("Device: %v", err)
	}
	t.Logf("device: model=%q serial=%q firmware=%q status=%v page_total=%v",
		device.Model, device.Serial, device.Firmware, deref(device.StatusCode), deref(device.PageTotal))
	if device.Model == "" {
		t.Error("model is empty")
	}
	if device.Serial == "" {
		t.Error("serial is empty")
	}

	supplies, err := c.Supplies()
	if err != nil {
		t.Fatalf("Supplies: %v", err)
	}
	if len(supplies) == 0 {
		t.Fatal("toner table returned no rows")
	}
	for _, s := range supplies {
		t.Logf("supply: idx=%d color=%q name=%q level=%d state=%s", s.Index, s.Color, s.Name, s.Level, s.State)
	}

	waste, err := c.WasteTonerPresent()
	t.Logf("waste toner present=%v err=%v", waste, err)

	pjl := &PJLClient{Address: target, Port: 9100, Timeout: 2 * time.Second}
	if st, err := pjl.Status(); err != nil {
		t.Logf("PJL status unavailable: %v", err)
	} else {
		t.Logf("PJL status: display=%q toner=%s online=%v code=%s", st.Display, st.Toner, st.Online, st.Code)
	}
	if pc, err := pjl.PageCount(); err != nil {
		t.Logf("PJL pagecount unavailable: %v", err)
	} else {
		t.Logf("PJL pagecount: total=%v mono=%v color=%v duplex=%v",
			deref(pc.Total), deref(pc.Mono), deref(pc.Color), deref(pc.Duplex))
	}
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
