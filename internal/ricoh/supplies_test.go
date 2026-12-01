package ricoh

import (
	"testing"

	"github.com/gosnmp/gosnmp"
)

func supplyPDU(col, idx int, typ gosnmp.Asn1BER, value any) gosnmp.SnmpPDU {
	return gosnmp.SnmpPDU{
		Name:  suppliesTableOID + "." + itoa(col) + "." + itoa(idx),
		Type:  typ,
		Value: value,
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func TestParseSuppliesRealDeviceLayout(t *testing.T) {
	// Layout observed on an M C2000: 1=Cyan, 2=Magenta, 3=Yellow, 4=Black.
	// Cyan is exhausted and reports 0 rather than -100.
	pdus := []gosnmp.SnmpPDU{
		supplyPDU(2, 1, gosnmp.OctetString, []byte("Cyan")),
		supplyPDU(3, 1, gosnmp.OctetString, []byte("Cyan Toner")),
		supplyPDU(4, 1, gosnmp.Integer, 10),
		supplyPDU(5, 1, gosnmp.Integer, 0),

		supplyPDU(2, 2, gosnmp.OctetString, []byte("Magenta")),
		supplyPDU(3, 2, gosnmp.OctetString, []byte("Magenta Toner")),
		supplyPDU(4, 2, gosnmp.Integer, 11),
		supplyPDU(5, 2, gosnmp.Integer, 20),

		supplyPDU(2, 3, gosnmp.OctetString, []byte("Yellow")),
		supplyPDU(5, 3, gosnmp.Integer, 20),

		supplyPDU(2, 4, gosnmp.OctetString, []byte("Black")),
		supplyPDU(5, 4, gosnmp.Integer, 20),
	}
	got := ParseSupplies(pdus)
	if len(got) != 4 {
		t.Fatalf("got %d supplies, want 4", len(got))
	}
	want := []struct {
		color string
		level int64
		state TonerState
	}{
		{"cyan", 0, TonerEmpty},
		{"magenta", 20, TonerLow},
		{"yellow", 20, TonerLow},
		{"black", 20, TonerLow},
	}
	for i, w := range want {
		if got[i].Color != w.color || got[i].Level != w.level || got[i].State != w.state {
			t.Errorf("supply[%d] = %+v, want color=%s level=%d state=%s", i, got[i], w.color, w.level, w.state)
		}
	}
}

func TestParseSuppliesUnknownAndMissing(t *testing.T) {
	pdus := []gosnmp.SnmpPDU{
		supplyPDU(2, 1, gosnmp.OctetString, []byte("Cyan")),
		supplyPDU(5, 1, gosnmp.Integer, -2),
		supplyPDU(2, 2, gosnmp.OctetString, []byte("Special TONER")),
	}
	got := ParseSupplies(pdus)
	if len(got) != 2 {
		t.Fatalf("got %d supplies", len(got))
	}
	if got[0].State != TonerUnknown {
		t.Errorf("state = %s, want unknown", got[0].State)
	}
	if got[1].Color != "special toner" {
		t.Errorf("unknown color = %q", got[1].Color)
	}
	if got[1].State != TonerUnknown {
		t.Errorf("missing level should be unknown, got %s", got[1].State)
	}
}

func TestParseSuppliesEmptyValues(t *testing.T) {
	if got := ParseSupplies(nil); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	// OIDs outside the table must be ignored.
	got := ParseSupplies([]gosnmp.SnmpPDU{{Name: "1.3.6.1.2.1.1.1.0", Type: gosnmp.OctetString, Value: []byte("x")}})
	if len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestTonerStateForLevel(t *testing.T) {
	cases := []struct {
		level    int64
		hasLevel bool
		want     TonerState
	}{
		{0, true, TonerEmpty},
		{-100, true, TonerEmpty},
		{1, true, TonerLow},
		{20, true, TonerLow},
		{21, true, TonerOK},
		{100, true, TonerOK},
		{-1, true, TonerUnknown},
		{-2, true, TonerUnknown},
		{-3, true, TonerUnknown},
		{0, false, TonerUnknown},
	}
	for _, c := range cases {
		if got := TonerStateForLevel(c.level, c.hasLevel); got != c.want {
			t.Errorf("TonerStateForLevel(%d, %v) = %s, want %s", c.level, c.hasLevel, got, c.want)
		}
	}
}

func TestNormalizeColor(t *testing.T) {
	cases := map[string]string{
		"Cyan":             "cyan",
		"CYAN":             "cyan",
		"Magenta Toner":    "magenta",
		"Yellow Cartridge": "yellow",
		"Black":            "black",
		"Waste Cartridge":  "waste",
		"":                 "",
		"Photo Blue":       "photo blue",
	}
	for in, want := range cases {
		if got := NormalizeColor(in); got != want {
			t.Errorf("NormalizeColor(%q) = %q, want %q", in, got, want)
		}
	}
}
