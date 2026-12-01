package ricoh

import (
	"sort"
	"strconv"
	"strings"

	"github.com/gosnmp/gosnmp"
)

const (
	// suppliesTableOID is ricohEngTonerTable (Ricoh private MIB).
	// 1 = index, 2 = color, 3 = supply name, 4 = type, 5 = level percent.
	suppliesTableOID = "1.3.6.1.4.1.367.3.2.1.2.24.1.1"

	// standardSuppliesDescriptionOID is prtMarkerSuppliesDescription from the
	// standard Printer-MIB. Only used to decide whether a waste cartridge row
	// exists; its level fields are unusable on this device.
	standardSuppliesDescriptionOID = "1.3.6.1.2.1.43.11.1.1.6"
)

// TonerState is the normalized toner state.
type TonerState string

const (
	TonerOK      TonerState = "ok"
	TonerLow     TonerState = "low"
	TonerEmpty   TonerState = "empty"
	TonerUnknown TonerState = "unknown"
)

// Supply is one row of ricohEngTonerTable.
type Supply struct {
	Index    int
	Color    string
	Name     string
	Type     int64
	Level    int64
	HasLevel bool
	State    TonerState
}

// Supplies fetches and parses the Ricoh toner table.
func (c *Client) Supplies() ([]Supply, error) {
	pdus, err := c.Walk(suppliesTableOID)
	if err != nil {
		return nil, err
	}
	return ParseSupplies(pdus), nil
}

// ParseSupplies groups the table columns by index and applies the color/state
// rules. Colors are taken from the device's .2 column at runtime; the index
// must never be assumed to map to a fixed color.
func ParseSupplies(pdus []gosnmp.SnmpPDU) []Supply {
	type row struct {
		color    string
		name     string
		typ      int64
		level    int64
		hasLevel bool
	}
	rows := make(map[int]*row)
	for _, p := range pdus {
		col, idx, ok := parseSupplyOID(p.Name)
		if !ok {
			continue
		}
		r := rows[idx]
		if r == nil {
			r = &row{}
			rows[idx] = r
		}
		switch col {
		case 2:
			if s, ok := PDUString(p); ok {
				r.color = s
			}
		case 3:
			if s, ok := PDUString(p); ok {
				r.name = s
			}
		case 4:
			if v, ok := PDUInt(p); ok {
				r.typ = v
			}
		case 5:
			if v, ok := PDUInt(p); ok {
				r.level = v
				r.hasLevel = true
			}
		}
	}

	idxList := make([]int, 0, len(rows))
	for idx := range rows {
		idxList = append(idxList, idx)
	}
	sort.Ints(idxList)

	out := make([]Supply, 0, len(idxList))
	for _, idx := range idxList {
		r := rows[idx]
		colorSource := r.color
		if strings.TrimSpace(colorSource) == "" {
			colorSource = r.name
		}
		out = append(out, Supply{
			Index:    idx,
			Color:    NormalizeColor(colorSource),
			Name:     r.name,
			Type:     r.typ,
			Level:    r.level,
			HasLevel: r.hasLevel,
			State:    TonerStateForLevel(r.level, r.hasLevel),
		})
	}
	return out
}

func parseSupplyOID(oid string) (col, idx int, ok bool) {
	oid = normOID(oid)
	suffix := strings.TrimPrefix(oid, suppliesTableOID+".")
	if suffix == oid || suffix == "" {
		return 0, 0, false
	}
	parts := strings.Split(suffix, ".")
	if len(parts) < 2 {
		return 0, 0, false
	}
	col, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, false
	}
	idx, err = strconv.Atoi(parts[len(parts)-1])
	if err != nil {
		return 0, 0, false
	}
	return col, idx, true
}

// NormalizeColor maps device color names to the stable label values used by
// the exporter. Unknown names are lower-cased and kept as-is.
func NormalizeColor(s string) string {
	l := strings.ToLower(strings.TrimSpace(s))
	switch {
	case l == "":
		return ""
	case strings.Contains(l, "cyan"):
		return "cyan"
	case strings.Contains(l, "magenta"):
		return "magenta"
	case strings.Contains(l, "yellow"):
		return "yellow"
	case strings.Contains(l, "black"):
		return "black"
	case strings.Contains(l, "waste"):
		return "waste"
	}
	return l
}

// TonerStateForLevel applies the Ricoh level semantics:
//
//	>= 0      percentage
//	0 or -100 empty (this device reports 0 for an exhausted cartridge)
//	1..20     low
//	> 20      ok
//	-1/-2/-3  unknown
func TonerStateForLevel(level int64, hasLevel bool) TonerState {
	if !hasLevel {
		return TonerUnknown
	}
	switch {
	case level == 0 || level <= -100:
		return TonerEmpty
	case level > 0 && level <= 20:
		return TonerLow
	case level > 20:
		return TonerOK
	}
	return TonerUnknown
}

// WasteTonerPresent reports whether a waste cartridge row exists in the
// standard supplies table. Returns an error when the table cannot be read, so
// callers can avoid emitting a misleading 0.
func (c *Client) WasteTonerPresent() (bool, error) {
	pdus, err := c.Walk(standardSuppliesDescriptionOID)
	if err != nil {
		return false, err
	}
	for _, p := range pdus {
		if s, ok := PDUString(p); ok && strings.Contains(strings.ToLower(s), "waste") {
			return true, nil
		}
	}
	return false, nil
}
