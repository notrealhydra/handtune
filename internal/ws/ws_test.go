package ws

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// echoServer upgrades and echoes every message back.
func echoServer(t *testing.T, check func(*http.Request) bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := Upgrade(w, r, check, 1<<20)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			op, data, err := c.ReadMessage()
			if err != nil {
				return
			}
			if err := c.WriteMessage(op, data); err != nil {
				return
			}
		}
	}))
}

type rawClient struct {
	c  net.Conn
	br *bufio.Reader
}

func dial(t *testing.T, srv *httptest.Server, origin string) (*rawClient, *http.Response) {
	t.Helper()
	c, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	k := make([]byte, 16)
	_, _ = rand.Read(k)
	key := base64.StdEncoding.EncodeToString(k)
	req := "GET / HTTP/1.1\r\nHost: " + strings.TrimPrefix(srv.URL, "http://") + "\r\n" +
		"Upgrade: websocket\r\nConnection: keep-alive, Upgrade\r\nSec-WebSocket-Version: 13\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\n"
	if origin != "" {
		req += "Origin: " + origin + "\r\n"
	}
	req += "\r\n"
	_, _ = c.Write([]byte(req))
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode == 101 {
		sum := sha1.Sum([]byte(key + guid))
		if got := resp.Header.Get("Sec-WebSocket-Accept"); got != base64.StdEncoding.EncodeToString(sum[:]) {
			t.Fatalf("bad accept header %q", got)
		}
	}
	return &rawClient{c: c, br: br}, resp
}

// frame builds a masked client frame.
func frame(fin bool, op int, payload []byte) []byte {
	var b bytes.Buffer
	b0 := byte(op)
	if fin {
		b0 |= 0x80
	}
	b.WriteByte(b0)
	switch l := len(payload); {
	case l <= 125:
		b.WriteByte(0x80 | byte(l))
	case l <= 0xFFFF:
		b.WriteByte(0x80 | 126)
		_ = binary.Write(&b, binary.BigEndian, uint16(l))
	default:
		b.WriteByte(0x80 | 127)
		_ = binary.Write(&b, binary.BigEndian, uint64(l))
	}
	mask := []byte{1, 2, 3, 4}
	b.Write(mask)
	for i, c := range payload {
		b.WriteByte(c ^ mask[i&3])
	}
	return b.Bytes()
}

// readFrame reads one unmasked server frame.
func (rc *rawClient) readFrame(t *testing.T) (op int, payload []byte) {
	t.Helper()
	_ = rc.c.SetReadDeadline(time.Now().Add(3 * time.Second))
	var h [2]byte
	if _, err := io.ReadFull(rc.br, h[:]); err != nil {
		t.Fatal(err)
	}
	op = int(h[0] & 0xF)
	l := int(h[1] & 0x7F)
	if l == 126 {
		var e [2]byte
		_, _ = io.ReadFull(rc.br, e[:])
		l = int(binary.BigEndian.Uint16(e[:]))
	} else if l == 127 {
		var e [8]byte
		_, _ = io.ReadFull(rc.br, e[:])
		l = int(binary.BigEndian.Uint64(e[:]))
	}
	payload = make([]byte, l)
	if _, err := io.ReadFull(rc.br, payload); err != nil {
		t.Fatal(err)
	}
	return
}

func TestEchoSizes(t *testing.T) {
	srv := echoServer(t, nil)
	defer srv.Close()
	rc, resp := dial(t, srv, "")
	defer rc.c.Close()
	if resp.StatusCode != 101 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	for _, n := range []int{0, 5, 125, 126, 300, 65535, 65536, 200000} {
		msg := bytes.Repeat([]byte{'a'}, n)
		_, _ = rc.c.Write(frame(true, OpText, msg))
		op, got := rc.readFrame(t)
		if op != OpText || !bytes.Equal(got, msg) {
			t.Fatalf("size %d: op=%d len=%d", n, op, len(got))
		}
	}
}

func TestFragmentationAndPing(t *testing.T) {
	srv := echoServer(t, nil)
	defer srv.Close()
	rc, _ := dial(t, srv, "")
	defer rc.c.Close()

	_, _ = rc.c.Write(frame(false, OpText, []byte("hel")))
	_, _ = rc.c.Write(frame(true, OpPing, []byte("p"))) // control frame between fragments
	_, _ = rc.c.Write(frame(true, 0x0, []byte("lo")))

	op, p := rc.readFrame(t)
	if op != OpPong || string(p) != "p" {
		t.Fatalf("want pong p, got op=%d %q", op, p)
	}
	op, p = rc.readFrame(t)
	if op != OpText || string(p) != "hello" {
		t.Fatalf("want hello, got op=%d %q", op, p)
	}
}

func TestCloseHandshake(t *testing.T) {
	srv := echoServer(t, nil)
	defer srv.Close()
	rc, _ := dial(t, srv, "")
	defer rc.c.Close()
	_, _ = rc.c.Write(frame(true, OpClose, []byte{0x03, 0xE8}))
	op, _ := rc.readFrame(t)
	if op != OpClose {
		t.Fatalf("want close frame, got %d", op)
	}
}

func TestProtocolErrors(t *testing.T) {
	srv := echoServer(t, nil)
	defer srv.Close()
	rc, _ := dial(t, srv, "")
	defer rc.c.Close()
	// Continuation frame without a started message.
	_, _ = rc.c.Write(frame(true, 0x0, []byte("x")))
	op, p := rc.readFrame(t)
	if op != OpClose || len(p) != 2 || binary.BigEndian.Uint16(p) != 1002 {
		t.Fatalf("want close 1002, got op=%d %v", op, p)
	}
}

func TestMessageTooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := Upgrade(w, r, nil, 100)
		if err != nil {
			return
		}
		defer c.Close()
		_, _, err = c.ReadMessage()
		if err != ErrTooLarge {
			t.Errorf("want ErrTooLarge, got %v", err)
		}
	}))
	defer srv.Close()
	rc, _ := dial(t, srv, "")
	defer rc.c.Close()
	_, _ = rc.c.Write(frame(true, OpText, bytes.Repeat([]byte{'x'}, 101)))
	op, p := rc.readFrame(t)
	if op != OpClose || binary.BigEndian.Uint16(p) != 1009 {
		t.Fatalf("want close 1009, got op=%d %v", op, p)
	}
}

func TestOriginRejected(t *testing.T) {
	srv := echoServer(t, func(r *http.Request) bool { return r.Header.Get("Origin") == "" })
	defer srv.Close()
	_, resp := dial(t, srv, "http://evil.example")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("want 403, got %d", resp.StatusCode)
	}
}

func TestNonUpgradeRejected(t *testing.T) {
	srv := echoServer(t, nil)
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}
