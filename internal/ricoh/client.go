// Package ricoh implements read-only SNMP (v2c) and PJL collection for
// RICOH multifunction printers.
package ricoh

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
)

// Client is a per-scrape SNMP session factory. It is not safe for concurrent
// use because each call opens its own connection.
type Client struct {
	Address   string
	Port      uint16
	Community string
	Timeout   time.Duration
	Retries   int
	MaxOids   int
	Logger    *slog.Logger
}

func (c *Client) connect() (*gosnmp.GoSNMP, error) {
	if c.Address == "" {
		return nil, errors.New("empty target address")
	}
	port := c.Port
	if port == 0 {
		port = 161
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	maxOids := c.MaxOids
	if maxOids <= 0 {
		maxOids = 25
	}
	g := &gosnmp.GoSNMP{
		Target:    c.Address,
		Port:      port,
		Community: c.Community,
		Version:   gosnmp.Version2c,
		Timeout:   timeout,
		Retries:   c.Retries,
		MaxOids:   maxOids,
	}
	if err := g.Connect(); err != nil {
		return nil, fmt.Errorf("snmp connect to %s: %w", c.Address, err)
	}
	return g, nil
}

// Walk walks a subtree. GETBULK is tried first because it is far cheaper, but
// this device has been observed returning an empty result (or an error) for
// bulk walks, so a GETNEXT walk is always attempted as a fallback.
func (c *Client) Walk(oid string) ([]gosnmp.SnmpPDU, error) {
	g, err := c.connect()
	if err != nil {
		return nil, err
	}
	defer g.Conn.Close()

	pdus, bulkErr := g.BulkWalkAll(oid)
	if bulkErr == nil && len(pdus) > 0 {
		return pdus, nil
	}
	pdus, walkErr := g.WalkAll(oid)
	if walkErr != nil {
		if bulkErr != nil {
			return nil, fmt.Errorf("walk %s: bulkwalk: %v; getnext: %w", oid, bulkErr, walkErr)
		}
		return nil, fmt.Errorf("walk %s: %w", oid, walkErr)
	}
	if len(pdus) == 0 && bulkErr != nil {
		c.logf("bulk walk returned an error and GETNEXT returned no data", "oid", oid, "error", bulkErr)
	}
	return pdus, nil
}

// GetMany performs a multi-OID GET. Missing objects are omitted from the
// result instead of failing the whole request. If the multi-GET fails (some
// agents reject oversized requests) each OID is retried individually.
func (c *Client) GetMany(oids []string) (map[string]gosnmp.SnmpPDU, []error) {
	out := make(map[string]gosnmp.SnmpPDU, len(oids))
	if len(oids) == 0 {
		return out, nil
	}
	g, err := c.connect()
	if err != nil {
		return out, []error{err}
	}
	defer g.Conn.Close()

	packet, err := g.Get(oids)
	if err != nil || packet == nil {
		var errs []error
		if err != nil {
			errs = append(errs, fmt.Errorf("multi-get: %w", err))
			// A timeout means the device is unreachable; retrying every OID
			// individually would multiply the wall-clock cost by len(oids).
			if isTimeoutError(err) {
				return out, errs
			}
		}
		for _, oid := range oids {
			one, gerr := g.Get([]string{oid})
			if gerr != nil {
				errs = append(errs, fmt.Errorf("get %s: %w", oid, gerr))
				continue
			}
			if one == nil {
				continue
			}
			for _, p := range one.Variables {
				if hasValue(p) {
					out[normOID(p.Name)] = p
				}
			}
		}
		return out, errs
	}
	for _, p := range packet.Variables {
		if hasValue(p) {
			out[normOID(p.Name)] = p
		}
	}
	return out, nil
}

func (c *Client) logf(msg string, args ...any) {
	if c.Logger != nil {
		c.Logger.Debug(msg, args...)
	}
}

// hasValue reports whether a PDU carries an actual value.
func hasValue(p gosnmp.SnmpPDU) bool {
	switch p.Type {
	case gosnmp.NoSuchObject, gosnmp.NoSuchInstance, gosnmp.EndOfMibView, gosnmp.UnknownType, gosnmp.Null:
		return false
	}
	return true
}

func normOID(oid string) string {
	return strings.TrimPrefix(oid, ".")
}

// isTimeoutError reports whether err is (or wraps) a network timeout.
func isTimeoutError(err error) bool {
	var nerr net.Error
	if errors.As(err, &nerr) && nerr.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "timeout") || strings.Contains(msg, "timed out")
}

// PDUString converts a PDU to a string.
func PDUString(p gosnmp.SnmpPDU) (string, bool) {
	switch v := p.Value.(type) {
	case string:
		return v, true
	case []byte:
		return string(v), true
	case nil:
		return "", false
	default:
		return fmt.Sprint(v), true
	}
}

// PDUInt converts a numeric PDU to an int64. Only integer-like BER types are
// accepted so a string OID can never be silently read as 0.
func PDUInt(p gosnmp.SnmpPDU) (int64, bool) {
	switch p.Type {
	case gosnmp.Integer, gosnmp.Counter32, gosnmp.Gauge32, gosnmp.TimeTicks,
		gosnmp.Counter64, gosnmp.Uinteger32:
	default:
		return 0, false
	}
	big := gosnmp.ToBigInt(p.Value)
	if big == nil || !big.IsInt64() {
		return 0, false
	}
	return big.Int64(), true
}
