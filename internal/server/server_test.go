package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/sshcomet/handtune/internal/library"
	"github.com/sshcomet/handtune/internal/player"
)

func newTestServer(t *testing.T) (*httptest.Server, *Server) {
	t.Helper()
	lib := library.New(&library.Demo{Count: 6})
	if err := lib.Rescan(context.Background()); err != nil {
		t.Fatal(err)
	}
	pl := player.New(lib)
	web := fstest.MapFS{"index.html": {Data: []byte("<h1>ui</h1>")}}
	s := New(Config{Addr: "127.0.0.1:0", Source: "demo", Version: "test", Web: web}, lib, pl)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(func() { s.Shutdown(context.Background()); ts.Close() })
	return ts, s
}

func doJSON(t *testing.T, method, url string, body any, hdr map[string]string) (*http.Response, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func TestRESTFlow(t *testing.T) {
	ts, _ := newTestServer(t)

	resp, data := doJSON(t, "GET", ts.URL+"/api/library", nil, nil)
	var lib struct {
		Source string
		Count  int
		Tracks []library.Track
	}
	if resp.StatusCode != 200 || json.Unmarshal(data, &lib) != nil || lib.Count != 6 || lib.Source != "demo" {
		t.Fatalf("library: %d %s", resp.StatusCode, data)
	}
	id := lib.Tracks[2].ID

	resp, data = doJSON(t, "POST", ts.URL+"/api/play", map[string]string{"id": id}, nil)
	var st player.State
	_ = json.Unmarshal(data, &st)
	if resp.StatusCode != 200 || !st.Playing || st.TrackID != id {
		t.Fatalf("play: %d %s", resp.StatusCode, data)
	}
	if resp, _ = doJSON(t, "POST", ts.URL+"/api/play", map[string]string{"id": "zzz"}, nil); resp.StatusCode != 404 {
		t.Fatalf("unknown track should 404, got %d", resp.StatusCode)
	}
	if resp, _ = doJSON(t, "POST", ts.URL+"/api/pause", nil, nil); resp.StatusCode != 200 {
		t.Fatal("pause failed")
	}
	_, data = doJSON(t, "GET", ts.URL+"/api/state", nil, nil)
	_ = json.Unmarshal(data, &st)
	if st.Playing {
		t.Fatal("should be paused")
	}
	_, data = doJSON(t, "POST", ts.URL+"/api/next", nil, nil)
	_ = json.Unmarshal(data, &st)
	if st.TrackID != lib.Tracks[3].ID || !st.Playing {
		t.Fatalf("next: %+v", st)
	}
	_, data = doJSON(t, "POST", ts.URL+"/api/volume", map[string]float64{"volume": 0.3}, nil)
	_ = json.Unmarshal(data, &st)
	if st.Volume != 0.3 {
		t.Fatalf("volume %v", st.Volume)
	}
	if resp, _ = doJSON(t, "POST", ts.URL+"/api/volume", map[string]string{}, nil); resp.StatusCode != 400 {
		t.Fatalf("empty volume body should 400, got %d", resp.StatusCode)
	}
	if resp, _ = doJSON(t, "POST", ts.URL+"/api/seek", map[string]float64{"position": 12}, nil); resp.StatusCode != 200 {
		t.Fatal("seek failed")
	}
	if resp, _ = doJSON(t, "GET", ts.URL+"/healthz", nil, nil); resp.StatusCode != 200 {
		t.Fatal("healthz failed")
	}
	if resp, data = doJSON(t, "GET", ts.URL+"/", nil, nil); resp.StatusCode != 200 || !strings.Contains(string(data), "ui") {
		t.Fatalf("static: %d %s", resp.StatusCode, data)
	}
	if resp.Header.Get("Content-Security-Policy") == "" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("security headers missing")
	}
}

func TestStreamSupportsRanges(t *testing.T) {
	ts, _ := newTestServer(t)
	_, data := doJSON(t, "GET", ts.URL+"/api/library", nil, nil)
	var lib struct{ Tracks []library.Track }
	_ = json.Unmarshal(data, &lib)
	url := ts.URL + lib.Tracks[0].StreamURL

	resp, full := doJSON(t, "GET", url, nil, nil)
	if resp.StatusCode != 200 || resp.Header.Get("Accept-Ranges") != "bytes" || resp.Header.Get("Content-Type") != "audio/wav" {
		t.Fatalf("stream: %d %v", resp.StatusCode, resp.Header)
	}
	resp, part := doJSON(t, "GET", url, nil, map[string]string{"Range": "bytes=1000-1999"})
	if resp.StatusCode != http.StatusPartialContent || len(part) != 1000 || !bytes.Equal(part, full[1000:2000]) {
		t.Fatalf("range: %d len=%d", resp.StatusCode, len(part))
	}
	if resp, _ = doJSON(t, "GET", ts.URL+"/api/tracks/nope/stream", nil, nil); resp.StatusCode != 404 {
		t.Fatalf("want 404, got %d", resp.StatusCode)
	}
}

func TestCover(t *testing.T) {
	ts, _ := newTestServer(t)
	resp, data := doJSON(t, "GET", ts.URL+"/api/tracks/demo-01/cover?size=128", nil, nil)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/svg+xml" || !bytes.HasPrefix(data, []byte("<svg")) {
		t.Fatalf("cover: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if resp, _ = doJSON(t, "GET", ts.URL+"/api/tracks/demo-01/cover?size=abc", nil, nil); resp.StatusCode != 400 {
		t.Fatalf("bad size should 400, got %d", resp.StatusCode)
	}
	if resp, _ = doJSON(t, "GET", ts.URL+"/api/tracks/nope/cover", nil, nil); resp.StatusCode != 404 {
		t.Fatalf("want 404, got %d", resp.StatusCode)
	}
}

func TestSecurityGuards(t *testing.T) {
	ts, _ := newTestServer(t)

	// Wrong content type (what a cross-site <form> would send).
	req, _ := http.NewRequest("POST", ts.URL+"/api/play", strings.NewReader(`{"id":"demo-01"}`))
	req.Header.Set("Content-Type", "text/plain")
	resp, _ := http.DefaultClient.Do(req)
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("want 415, got %d", resp.StatusCode)
	}
	// Cross-origin state change.
	resp, _ = doJSON(t, "POST", ts.URL+"/api/pause", nil, map[string]string{"Origin": "http://evil.example"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin POST: want 403, got %d", resp.StatusCode)
	}
	// Same-origin is fine.
	resp, _ = doJSON(t, "POST", ts.URL+"/api/pause", nil, map[string]string{"Origin": ts.URL})
	if resp.StatusCode != 200 {
		t.Fatalf("same-origin POST: want 200, got %d", resp.StatusCode)
	}
	// DNS rebinding: attacker hostname resolving to 127.0.0.1.
	req, _ = http.NewRequest("GET", ts.URL+"/api/state", nil)
	req.Host = "evil.example"
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("rebinding: want 403, got %d", resp.StatusCode)
	}
	// Oversized body.
	big := strings.NewReader(`{"id":"` + strings.Repeat("a", 100<<10) + `"}`)
	req, _ = http.NewRequest("POST", ts.URL+"/api/play", big)
	req.Header.Set("Content-Type", "application/json")
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized body: want 400, got %d", resp.StatusCode)
	}
}

// ---- WebSocket client ----------------------------------------------------

type wsClient struct {
	t  *testing.T
	c  net.Conn
	br *bufio.Reader
}

func wsDial(t *testing.T, ts *httptest.Server, origin string) (*wsClient, int) {
	t.Helper()
	host := strings.TrimPrefix(ts.URL, "http://")
	c, err := net.Dial("tcp", host)
	if err != nil {
		t.Fatal(err)
	}
	k := make([]byte, 16)
	_, _ = rand.Read(k)
	req := "GET /ws HTTP/1.1\r\nHost: " + host + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: " + base64.StdEncoding.EncodeToString(k) + "\r\n"
	if origin != "" {
		req += "Origin: " + origin + "\r\n"
	}
	_, _ = c.Write([]byte(req + "\r\n"))
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	cl := &wsClient{t: t, c: c, br: br}
	t.Cleanup(func() { c.Close() })
	return cl, resp.StatusCode
}

func (w *wsClient) send(v any) {
	payload, _ := json.Marshal(v)
	var b bytes.Buffer
	b.WriteByte(0x81)
	switch l := len(payload); {
	case l <= 125:
		b.WriteByte(0x80 | byte(l))
	default:
		b.WriteByte(0x80 | 126)
		_ = binary.Write(&b, binary.BigEndian, uint16(l))
	}
	mask := []byte{9, 8, 7, 6}
	b.Write(mask)
	for i, c := range payload {
		b.WriteByte(c ^ mask[i&3])
	}
	_, _ = w.c.Write(b.Bytes())
}

// recv returns the next text message, or nil on timeout.
func (w *wsClient) recv(d time.Duration) map[string]any {
	_ = w.c.SetReadDeadline(time.Now().Add(d))
	for {
		var h [2]byte
		if _, err := io.ReadFull(w.br, h[:]); err != nil {
			return nil
		}
		l := int(h[1] & 0x7F)
		if l == 126 {
			var e [2]byte
			_, _ = io.ReadFull(w.br, e[:])
			l = int(binary.BigEndian.Uint16(e[:]))
		}
		p := make([]byte, l)
		if _, err := io.ReadFull(w.br, p); err != nil {
			return nil
		}
		if h[0]&0xF != 1 {
			continue // skip control frames
		}
		var m map[string]any
		if err := json.Unmarshal(p, &m); err != nil {
			w.t.Fatalf("bad json from server: %s", p)
		}
		return m
	}
}

// expect waits for a message of the given type, skipping others.
func (w *wsClient) expect(typ string) map[string]any {
	w.t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		m := w.recv(500 * time.Millisecond)
		if m != nil && m["type"] == typ {
			return m
		}
	}
	w.t.Fatalf("timed out waiting for %q", typ)
	return nil
}

func TestWebSocketHelloAndRelay(t *testing.T) {
	ts, _ := newTestServer(t)
	a, code := wsDial(t, ts, "")
	if code != 101 {
		t.Fatalf("status %d", code)
	}
	b, _ := wsDial(t, ts, "")

	if m := a.expect("hello"); m["version"] != "test" {
		t.Fatalf("hello: %v", m)
	}
	a.expect("state")
	b.expect("hello")
	b.expect("state")

	// Cursor from A reaches B (clamped), not A.
	a.send(map[string]any{"type": "cursor", "x": 1.7, "y": -3, "visible": true, "junk": "dropped"})
	m := b.expect("cursor")
	if m["x"] != 1.0 || m["y"] != 0.0 || m["visible"] != true {
		t.Fatalf("cursor not clamped: %v", m)
	}
	if _, has := m["junk"]; has {
		t.Fatal("unknown fields must not be relayed")
	}
	if got := a.recv(150 * time.Millisecond); got != nil && got["type"] == "cursor" {
		t.Fatal("sender received its own cursor")
	}

	// Gesture relays.
	a.send(map[string]any{"type": "gesture", "name": "select"})
	if m := b.expect("gesture"); m["name"] != "select" {
		t.Fatalf("gesture: %v", m)
	}

	// Playback command: every client, including the sender, gets the new state.
	a.send(map[string]any{"type": "cmd", "action": "play", "id": "demo-03"})
	for _, c := range []*wsClient{a, b} {
		st := c.expect("state")["state"].(map[string]any)
		if st["trackId"] != "demo-03" || st["playing"] != true {
			t.Fatalf("state after play: %v", st)
		}
	}

	// Errors go back to the sender only.
	a.send(map[string]any{"type": "cmd", "action": "play", "id": "nope"})
	a.expect("error")
	a.send(map[string]any{"type": "cursor", "x": "abc"})
	a.expect("error")
	a.send(map[string]any{"type": "bogus"})
	a.expect("error")
	a.send(map[string]any{"type": "gesture", "name": strings.Repeat("x", 100)})
	a.expect("error")

	// Progress is recorded without broadcast; seek is.
	a.send(map[string]any{"type": "progress", "trackId": "demo-03", "position": 7.5, "duration": 45})
	a.send(map[string]any{"type": "cmd", "action": "seek", "position": 20})
	st := b.expect("state")["state"].(map[string]any)
	if st["position"] != 20.0 {
		t.Fatalf("seek state: %v", st)
	}
}

func TestWebSocketRejectsForeignOrigin(t *testing.T) {
	ts, _ := newTestServer(t)
	if _, code := wsDial(t, ts, "http://evil.example"); code != http.StatusForbidden {
		t.Fatalf("want 403, got %d", code)
	}
	if _, code := wsDial(t, ts, ts.URL); code != 101 {
		t.Fatalf("same origin should connect, got %d", code)
	}
}

func TestGesturePostRelaysToSockets(t *testing.T) {
	ts, _ := newTestServer(t)
	a, _ := wsDial(t, ts, "")
	a.expect("state")

	resp, _ := doJSON(t, "POST", ts.URL+"/api/gesture", map[string]any{"type": "gesture", "name": "swipe_left", "x": 0.5, "y": 0.5}, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("want 202, got %d", resp.StatusCode)
	}
	m := a.expect("gesture")
	if m["name"] != "swipe_left" {
		t.Fatalf("%v", m)
	}
	if resp, _ = doJSON(t, "POST", ts.URL+"/api/gesture", map[string]any{"type": "play"}, nil); resp.StatusCode != 400 {
		t.Fatalf("invalid gesture should 400, got %d", resp.StatusCode)
	}
}

func TestSourceEndpoint(t *testing.T) {
	lib := library.New(&library.Demo{Count: 3})
	_ = lib.Rescan(context.Background())
	pl := player.New(lib)
	s := New(Config{
		Addr:   "127.0.0.1:0",
		Source: "demo",
		NewURLProvider: func(u string) library.Provider {
			return &library.Demo{Count: 5}
		},
	}, lib, pl)
	h := s.Handler()

	// Invalid URL is rejected with 400 without replacing the existing library.
	req := httptest.NewRequest("POST", "http://127.0.0.1:8080/api/source", strings.NewReader(`{"url":"https://evil.example/x"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || lib.Len() != 3 {
		t.Fatalf("bad source: code=%d len=%d", rec.Code, lib.Len())
	}

	// Valid Spotify/YouTube Music URL replaces the library via LoadProviders.
	req = httptest.NewRequest("POST", "http://127.0.0.1:8080/api/source", strings.NewReader(`{"url":"https://open.spotify.com/playlist/37i9dQZF1DX3csziQj0d5b"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || lib.Len() != 5 {
		t.Fatalf("valid source: code=%d len=%d body=%s", rec.Code, lib.Len(), rec.Body.String())
	}
}
