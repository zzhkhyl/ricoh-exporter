package ricoh

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

const (
	// PJL UEL sequence terminates a PJL job.
	uel = "\x1b%-12345X"
	// PJL responses may be terminated by a form feed.
	pjlTerminator = 0x0c
	maxPJLBytes   = 64 * 1024
	// idleTimeout is how long to wait for more data before assuming the
	// device has finished sending a response.
	idleTimeout = 200 * time.Millisecond
)

// PJLClient opens PJL sessions against the RAW/JetDirect port.
type PJLClient struct {
	Address string
	Port    int
	Timeout time.Duration
}

// PJLSession is a single TCP connection carrying one or more PJL queries.
// Reusing one connection matters on the M C2000: opening a new connection per
// command makes the device answer the second one several hundred ms later.
type PJLSession struct {
	conn    net.Conn
	timeout time.Duration
}

// PJLStatus is the parsed @PJL INFO STATUS response.
type PJLStatus struct {
	Display string
	Toner   string
	Online  *bool
	Warning string
	Code    string
}

// PJLPageCount is the parsed @PJL INFO PAGECOUNT response.
type PJLPageCount struct {
	Total  *int64
	Mono   *int64
	Color  *int64
	Duplex *int64
}

// Open dials the printer and returns a reusable session.
func (p *PJLClient) Open() (*PJLSession, error) {
	port := p.Port
	if port == 0 {
		port = 9100
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	addr := net.JoinHostPort(p.Address, strconv.Itoa(port))
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, fmt.Errorf("pjl dial %s: %w", addr, err)
	}
	return &PJLSession{conn: conn, timeout: timeout}, nil
}

// Close ends the PJL job and closes the connection.
func (s *PJLSession) Close() error {
	if s == nil || s.conn == nil {
		return nil
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
	_, _ = s.conn.Write([]byte(uel + "\r\n"))
	return s.conn.Close()
}

// Status queries @PJL INFO STATUS.
func (s *PJLSession) Status() (*PJLStatus, error) {
	kv, err := s.Query("@PJL INFO STATUS")
	if err != nil {
		return nil, err
	}
	return parsePJLStatus(kv), nil
}

// PageCount queries @PJL INFO PAGECOUNT.
func (s *PJLSession) PageCount() (*PJLPageCount, error) {
	kv, err := s.Query("@PJL INFO PAGECOUNT")
	if err != nil {
		return nil, err
	}
	return parsePJLPageCount(kv), nil
}

// Query sends one PJL command and returns the parsed response.
func (s *PJLSession) Query(cmd string) (map[string]string, error) {
	if s == nil || s.conn == nil {
		return nil, errors.New("pjl: session is closed")
	}
	deadline := time.Now().Add(s.timeout)
	if err := s.conn.SetDeadline(deadline); err != nil {
		return nil, fmt.Errorf("pjl set deadline: %w", err)
	}
	if _, err := s.conn.Write([]byte(cmd + "\r\n")); err != nil {
		return nil, fmt.Errorf("pjl write: %w", err)
	}

	buf := make([]byte, 0, 2048)
	chunk := make([]byte, 1024)
	for len(buf) < maxPJLBytes {
		n, rerr := s.conn.Read(chunk)
		if n > 0 {
			buf = append(buf, chunk[:n]...)
			if pjlResponseComplete(cmd, buf) {
				break
			}
			idle := time.Now().Add(idleTimeout)
			if idle.After(deadline) {
				idle = deadline
			}
			_ = s.conn.SetReadDeadline(idle)
		}
		if rerr != nil {
			var nerr net.Error
			if errors.As(rerr, &nerr) && nerr.Timeout() && len(buf) > 0 {
				// Idle timeout: the device finished sending.
				break
			}
			if len(buf) == 0 {
				return nil, fmt.Errorf("pjl read: %w", rerr)
			}
			break
		}
	}
	if len(buf) == 0 {
		return nil, errors.New("pjl: empty response")
	}
	return parsePJL(buf), nil
}

// Status opens a short-lived session and queries STATUS.
func (p *PJLClient) Status() (*PJLStatus, error) {
	s, err := p.Open()
	if err != nil {
		return nil, err
	}
	defer s.Close()
	return s.Status()
}

// PageCount opens a short-lived session and queries PAGECOUNT.
func (p *PJLClient) PageCount() (*PJLPageCount, error) {
	s, err := p.Open()
	if err != nil {
		return nil, err
	}
	defer s.Close()
	return s.PageCount()
}

func parsePJLStatus(kv map[string]string) *PJLStatus {
	st := &PJLStatus{
		Display: kv["DISPLAY"],
		Toner:   kv["TONER"],
		Warning: kv["WARNING"],
		Code:    kv["CODE"],
	}
	if v, ok := kv["ONLINE"]; ok {
		online := strings.EqualFold(v, "TRUE")
		st.Online = &online
	}
	return st
}

func parsePJLPageCount(kv map[string]string) *PJLPageCount {
	return &PJLPageCount{
		Total:  parsePJLInt(kv["PAGECOUNT"]),
		Mono:   parsePJLInt(kv["MONOPAGECOUNT"]),
		Color:  parsePJLInt(kv["COLORPAGECOUNT"]),
		Duplex: parsePJLInt(kv["DUPLEX"]),
	}
}

// pjlResponseComplete reports whether a response is known to be complete.
// STATUS terminates with a form feed; PAGECOUNT on the M C2000 does not, so it
// is considered complete once all documented fields have arrived.
func pjlResponseComplete(cmd string, buf []byte) bool {
	if bytes.IndexByte(buf, pjlTerminator) >= 0 {
		return true
	}
	if strings.Contains(cmd, "PAGECOUNT") {
		marker := []byte("DUPLEX=")
		i := bytes.Index(buf, marker)
		// Wait for the newline after the last value so a response split across
		// TCP segments is not truncated mid-number.
		return i >= 0 && bytes.IndexByte(buf[i+len(marker):], '\n') >= 0
	}
	return false
}

// parsePJL turns a raw PJL response into a KEY=VALUE map.
func parsePJL(raw []byte) map[string]string {
	out := make(map[string]string)
	for _, line := range bytes.Split(raw, []byte("\n")) {
		line = bytes.TrimRight(line, "\r\x00\x0c \t")
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		i := bytes.IndexByte(line, '=')
		if i <= 0 {
			continue
		}
		key := strings.ToUpper(strings.TrimSpace(string(line[:i])))
		if !isPJLKey(key) {
			continue
		}
		out[key] = decodePJLValue(line[i+1:])
	}
	return out
}

// isPJLKey filters out echo lines and prose. PJL keys are short ASCII tokens.
func isPJLKey(key string) bool {
	if len(key) == 0 || len(key) > 40 {
		return false
	}
	for _, r := range key {
		if (r < 'A' || r > 'Z') && r != '_' && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func decodePJLValue(raw []byte) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		raw = raw[1 : len(raw)-1]
		raw = bytes.ReplaceAll(raw, []byte(`\"`), []byte(`"`))
		raw = bytes.ReplaceAll(raw, []byte(`\\`), []byte(`\`))
	}
	return decodePJLText(raw)
}

// decodePJLText returns UTF-8. CHINA-market devices may emit GBK text in
// DISPLAY; bytes that are not valid UTF-8 are decoded as GBK when possible.
func decodePJLText(b []byte) string {
	b = bytes.Trim(b, "\x00\x0c \t\r\n")
	if utf8.Valid(b) {
		return string(b)
	}
	if out, _, err := transform.Bytes(simplifiedchinese.GBK.NewDecoder(), b); err == nil {
		return strings.TrimSpace(string(out))
	}
	return strings.ToValidUTF8(string(b), "?")
}

func parsePJLInt(s string) *int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil
	}
	return &v
}
