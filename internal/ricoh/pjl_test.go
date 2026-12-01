package ricoh

import (
	"net"
	"strconv"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

const sampleStatus = "@PJL INFO STATUS\r\n" +
	"DISPLAY=\"Replace Toner: Cyan\"\r\n" +
	"ONLINE=TRUE\r\n" +
	"TONER=0111\r\n" +
	"WARNING=NO WARNING\r\n" +
	"CODE=40306\r\n" +
	"\x0c"

const samplePageCount = "@PJL INFO PAGECOUNT\r\n" +
	"PAGECOUNT=50680\r\n" +
	"MONOPAGECOUNT=18363\r\n" +
	"COLORPAGECOUNT=32317\r\n" +
	"DUPLEX=7920\r\n" +
	"\x0c"

func TestParsePJLStatus(t *testing.T) {
	kv := parsePJL([]byte(sampleStatus))
	if got := kv["DISPLAY"]; got != "Replace Toner: Cyan" {
		t.Errorf("DISPLAY = %q", got)
	}
	if got := kv["TONER"]; got != "0111" {
		t.Errorf("TONER = %q", got)
	}
	if got := kv["ONLINE"]; got != "TRUE" {
		t.Errorf("ONLINE = %q", got)
	}
	if got := kv["CODE"]; got != "40306" {
		t.Errorf("CODE = %q", got)
	}
	if _, ok := kv["@PJL INFO STATUS"]; ok {
		t.Error("command echo should not be parsed as a key")
	}
}

func TestParsePJLPageCount(t *testing.T) {
	kv := parsePJL([]byte(samplePageCount))
	for key, want := range map[string]int64{
		"PAGECOUNT": 50680, "MONOPAGECOUNT": 18363, "COLORPAGECOUNT": 32317, "DUPLEX": 7920,
	} {
		v := parsePJLInt(kv[key])
		if v == nil || *v != want {
			t.Errorf("%s = %v, want %d", key, v, want)
		}
	}
}

func TestDecodePJLQuotedValue(t *testing.T) {
	kv := parsePJL([]byte("DISPLAY=\"Say \\\"hi\\\" \\\\ bye\"\r\n\x0c"))
	if got := kv["DISPLAY"]; got != `Say "hi" \ bye` {
		t.Errorf("got %q", got)
	}
}

func TestDecodePJLGBK(t *testing.T) {
	encoded, _, err := transform.Bytes(simplifiedchinese.GBK.NewEncoder(), []byte("碳粉已用尽"))
	if err != nil {
		t.Fatal(err)
	}
	raw := append([]byte("DISPLAY=\""), encoded...)
	raw = append(raw, []byte("\"\r\n\x0c")...)
	kv := parsePJL(raw)
	if got := kv["DISPLAY"]; got != "碳粉已用尽" {
		t.Errorf("GBK decode = %q", got)
	}
}

func TestParsePJLInt(t *testing.T) {
	if got := parsePJLInt("42"); got == nil || *got != 42 {
		t.Errorf("got %v", got)
	}
	if got := parsePJLInt(""); got != nil {
		t.Errorf("empty should be nil, got %v", got)
	}
	if got := parsePJLInt("abc"); got != nil {
		t.Errorf("non-numeric should be nil, got %v", got)
	}
}

// fakePJLServer returns a local listener that answers one request with the
// given payload and keeps the connection open.
func fakePJLServer(t *testing.T, payload string) (port int, done func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		buf := make([]byte, 256)
		_, _ = conn.Read(buf)
		_, _ = conn.Write([]byte(payload))
		time.Sleep(1500 * time.Millisecond) // simulate a device that never closes
		_ = conn.Close()
	}()
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	p, _ := strconv.Atoi(portStr)
	return p, func() { _ = ln.Close() }
}

func TestPageCountWithoutTerminator(t *testing.T) {
	// PAGECOUNT responses on the M C2000 carry no form feed; the client must
	// stop after a short idle period instead of waiting for the full timeout.
	port, done := fakePJLServer(t, "PAGECOUNT=50680\r\nMONOPAGECOUNT=18363\r\nCOLORPAGECOUNT=32317\r\nDUPLEX=7920\r\n")
	defer done()

	start := time.Now()
	pc, err := (&PJLClient{Address: "127.0.0.1", Port: port, Timeout: 3 * time.Second}).PageCount()
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("PageCount: %v", err)
	}
	if pc.Total == nil || *pc.Total != 50680 {
		t.Fatalf("total = %v", pc.Total)
	}
	if elapsed > 1500*time.Millisecond {
		t.Errorf("took %v; idle termination is not applied", elapsed)
	}
}

func TestStatusWithTerminator(t *testing.T) {
	port, done := fakePJLServer(t, sampleStatus)
	defer done()
	st, err := (&PJLClient{Address: "127.0.0.1", Port: port, Timeout: 3 * time.Second}).Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.Display != "Replace Toner: Cyan" || st.Toner != "0111" || st.Online == nil || !*st.Online {
		t.Fatalf("unexpected status: %+v", st)
	}
}

func TestSessionTwoQueries(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 256)
		for _, resp := range []string{sampleStatus, samplePageCount} {
			if _, err := conn.Read(buf); err != nil {
				return
			}
			if _, err := conn.Write([]byte(resp)); err != nil {
				return
			}
		}
		time.Sleep(500 * time.Millisecond)
	}()

	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	sess, err := (&PJLClient{Address: "127.0.0.1", Port: port, Timeout: 2 * time.Second}).Open()
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	st, err := sess.Status()
	if err != nil || st.Display != "Replace Toner: Cyan" {
		t.Fatalf("status = %+v, err = %v", st, err)
	}
	pc, err := sess.PageCount()
	if err != nil || pc.Total == nil || *pc.Total != 50680 {
		t.Fatalf("pagecount = %+v, err = %v", pc, err)
	}
}

func TestParsePJLIgnoresProse(t *testing.T) {
	kv := parsePJL([]byte("some random text\r\nKEY WITH SPACES=1\r\nOK=YES\r\n\x0c"))
	if _, ok := kv["KEY WITH SPACES"]; ok {
		t.Error("key with spaces should be ignored")
	}
	if kv["OK"] != "YES" {
		t.Errorf("OK = %q", kv["OK"])
	}
}
