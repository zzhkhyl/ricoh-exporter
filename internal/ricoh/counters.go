package ricoh

import (
	"errors"

	"github.com/gosnmp/gosnmp"
)

// Device OIDs (verified against RICOH M C2000, firmware 2.03).
const (
	OIDModel      = "1.3.6.1.4.1.367.3.2.1.1.1.1.0"
	OIDFirmware   = "1.3.6.1.4.1.367.3.2.1.1.1.2.0"
	OIDMarket     = "1.3.6.1.4.1.367.3.2.1.1.1.8.0"
	OIDSerial     = "1.3.6.1.4.1.367.3.2.1.2.1.4.0"
	OIDSysDescr   = "1.3.6.1.2.1.1.1.0"
	OIDSysName    = "1.3.6.1.2.1.1.5.0"
	OIDPageTotal  = "1.3.6.1.4.1.367.3.2.1.2.19.1.0"
	OIDCounter2   = "1.3.6.1.4.1.367.3.2.1.2.19.2.0"
	OIDCounter4   = "1.3.6.1.4.1.367.3.2.1.2.19.4.0"
	OIDStatusCode = "1.3.6.1.4.1.367.3.2.1.2.13.3.0"
)

// Device holds the device information and raw counters read over SNMP.
// Pointer fields are nil when the device did not return a value.
type Device struct {
	Model      string
	Firmware   string
	Serial     string
	Market     string
	SysDescr   string
	SysName    string
	PageTotal  *int64
	Counter2   *int64
	Counter4   *int64
	StatusCode *int64
}

var deviceOIDs = []string{
	OIDModel, OIDFirmware, OIDMarket, OIDSerial,
	OIDSysDescr, OIDSysName,
	OIDPageTotal, OIDCounter2, OIDCounter4, OIDStatusCode,
}

// Device reads device identity and counters in a single GET. Partial results
// are returned as long as at least one OID answered.
func (c *Client) Device() (*Device, error) {
	vals, errs := c.GetMany(deviceOIDs)
	if len(vals) == 0 {
		if len(errs) > 0 {
			return nil, errors.Join(errs...)
		}
		return nil, errors.New("no device data returned")
	}
	d := &Device{
		Model:      stringAt(vals, OIDModel),
		Firmware:   stringAt(vals, OIDFirmware),
		Serial:     stringAt(vals, OIDSerial),
		Market:     stringAt(vals, OIDMarket),
		SysDescr:   stringAt(vals, OIDSysDescr),
		SysName:    stringAt(vals, OIDSysName),
		PageTotal:  intAt(vals, OIDPageTotal),
		Counter2:   intAt(vals, OIDCounter2),
		Counter4:   intAt(vals, OIDCounter4),
		StatusCode: intAt(vals, OIDStatusCode),
	}
	return d, nil
}

func stringAt(vals map[string]gosnmp.SnmpPDU, oid string) string {
	p, ok := vals[oid]
	if !ok {
		return ""
	}
	s, _ := PDUString(p)
	return s
}

func intAt(vals map[string]gosnmp.SnmpPDU, oid string) *int64 {
	p, ok := vals[oid]
	if !ok {
		return nil
	}
	v, ok := PDUInt(p)
	if !ok {
		return nil
	}
	return &v
}
