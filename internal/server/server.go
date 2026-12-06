// Package server wires the library, player and WebSocket hub to HTTP.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sshcomet/handtune/internal/library"
	"github.com/sshcomet/handtune/internal/player"
	"github.com/sshcomet/handtune/internal/ws"
)

// Config configures a Server.
type Config struct {
	Addr           string   // listen address, used to decide the Host-header policy
	Source         string   // human-readable library source ("demo", "local", "ytmusic")
	Version        string   // reported to clients
	AllowedOrigins []string // extra browser origins allowed to use the API/WebSocket
	Web            fs.FS    // static UI files
	Logger         *slog.Logger
	// Optional factory for switching to a Spotify/YouTube Music URL via POST /api/source.
	// Defaults to &library.YTMusic{PlaylistURL: url}.
	NewURLProvider func(url string) library.Provider
}

// Server is the HandTune HTTP/WebSocket application.
type Server struct {
	cfg          Config
	lib          *library.Library
	pl           *player.Player
	hub          *Hub
	log          *slog.Logger
	loopbackOnly bool
	srcMu        sync.RWMutex
	source       string
}

// New builds a Server and subscribes it to player changes.
func New(cfg Config, lib *library.Library, pl *player.Player) *Server {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s := &Server{cfg: cfg, lib: lib, pl: pl, hub: newHub(), log: cfg.Logger, source: cfg.Source}
	s.loopbackOnly = isLoopbackAddr(cfg.Addr)
	pl.OnChange(func(st player.State) {
		s.hub.broadcastJSON(map[string]any{"type": "state", "state": st}, nil, false)
	})
	return s
}

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": s.cfg.Version, "clients": s.hub.Count()})
	})

	mux.HandleFunc("GET /api/library", s.handleLibrary)
	mux.HandleFunc("POST /api/rescan", s.handleRescan)
	mux.HandleFunc("POST /api/source", s.handleSource)
	mux.HandleFunc("GET /api/tracks/{id}/stream", s.handleStream)
	mux.HandleFunc("GET /api/tracks/{id}/cover", s.handleCover)

	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.pl.State())
	})
	mux.HandleFunc("POST /api/play", s.handlePlay)
	mux.HandleFunc("POST /api/pause", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.pl.Pause())
	})
	mux.HandleFunc("POST /api/resume", s.stateOrErr(s.pl.Resume))
	mux.HandleFunc("POST /api/toggle", s.stateOrErr(s.pl.Toggle))
	mux.HandleFunc("POST /api/next", s.stateOrErr(s.pl.Next))
	mux.HandleFunc("POST /api/prev", s.stateOrErr(s.pl.Prev))
	mux.HandleFunc("POST /api/seek", s.handleSeek)
	mux.HandleFunc("POST /api/volume", s.handleVolume)

	mux.HandleFunc("POST /api/gesture", s.handleGesturePost)
	mux.HandleFunc("GET /ws", s.handleWS)

	if s.cfg.Web != nil {
		static := http.FileServer(http.FS(s.cfg.Web))
		mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache")
			static.ServeHTTP(w, r)
		}))
	}
	return s.guard(mux)
}

// Shutdown disconnects WebSocket clients; call before http.Server.Shutdown.
func (s *Server) Shutdown(ctx context.Context) { s.hub.closeAll() }

// ------------------------------------------------------------------ guard

// The CDN hosts are only used if MediaPipe is not self-hosted under /vendor/mediapipe
// (see scripts/vendor-mediapipe.sh). 'wasm-unsafe-eval' lets the browser compile
// MediaPipe's WebAssembly; it does not allow eval() of strings.
const csp = "default-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; " +
	"connect-src 'self' ws: wss: https://cdn.jsdelivr.net https://storage.googleapis.com; " +
	"style-src 'self'; script-src 'self' 'wasm-unsafe-eval' https://cdn.jsdelivr.net; " +
	"worker-src 'self' blob:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"

// guard blocks DNS-rebinding (Host check when bound to loopback) and
// cross-site requests (Origin check on anything that changes state), then
// adds security headers.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.loopbackOnly && !isLoopbackHost(hostOnly(r.Host)) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if r.Header.Get("Origin") != "" && !s.originAllowed(r) {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", csp)
		h.Set("Permissions-Policy", "camera=(self), microphone=(), geolocation=()")
		next.ServeHTTP(w, r)
	})
}

// originAllowed accepts a request whose Origin matches its Host, or one of the
// configured extra origins. A missing Origin (curl, Python, native clients) is
// allowed: only browsers send it, and browsers are the cross-site threat.
func (s *Server) originAllowed(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	if err != nil {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	for _, a := range s.cfg.AllowedOrigins {
		if strings.EqualFold(strings.TrimRight(a, "/"), strings.TrimRight(o, "/")) {
			return true
		}
	}
	return false
}

func hostOnly(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		return host
	}
	return strings.Trim(h, "[]")
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}
	return isLoopbackHost(host)
}

// --------------------------------------------------------------- helpers

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// decodeBody reads a small JSON object. Requiring the JSON content type means
// a cross-site form post cannot reach the handlers.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		writeErr(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func (s *Server) playerErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, player.ErrUnknownTrack):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, player.ErrNoTracks):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) stateOrErr(fn func() (player.State, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := fn()
		if err != nil {
			s.playerErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, st)
	}
}

// -------------------------------------------------------------- handlers

func (s *Server) getSource() string {
	s.srcMu.RLock()
	defer s.srcMu.RUnlock()
	return s.source
}

func (s *Server) setSource(src string) {
	s.srcMu.Lock()
	s.source = src
	s.srcMu.Unlock()
}

func (s *Server) handleLibrary(w http.ResponseWriter, r *http.Request) {
	tracks := s.lib.Tracks()
	writeJSON(w, http.StatusOK, map[string]any{"source": s.getSource(), "count": len(tracks), "tracks": tracks})
}

func (s *Server) handleRescan(w http.ResponseWriter, r *http.Request) {
	if err := s.lib.Rescan(r.Context()); err != nil {
		s.log.Warn("rescan finished with errors", "err", err)
	}
	s.hub.broadcastJSON(map[string]any{"type": "library", "count": s.lib.Len()}, nil, false)
	writeJSON(w, http.StatusOK, map[string]any{"count": s.lib.Len()})
}

func (s *Server) handleSource(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL string `json:"url"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	rawURL := strings.TrimSpace(body.URL)
	if rawURL == "" {
		writeErr(w, http.StatusBadRequest, "url is required")
		return
	}
	if err := library.ValidateSourceURL(rawURL); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var prov library.Provider
	if s.cfg.NewURLProvider != nil {
		prov = s.cfg.NewURLProvider(rawURL)
	} else {
		prov = &library.YTMusic{PlaylistURL: rawURL}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if err := s.lib.LoadProviders(ctx, prov); err != nil {
		s.log.Warn("load source failed", "url", rawURL, "err", err)
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.setSource(prov.Name())
	if cur := s.pl.State().TrackID; cur != "" {
		if _, ok := s.lib.Get(cur); !ok {
			s.pl.Pause()
		}
	}
	tracks := s.lib.Tracks()
	s.hub.broadcastJSON(map[string]any{"type": "library", "count": len(tracks)}, nil, false)
	writeJSON(w, http.StatusOK, map[string]any{"source": s.getSource(), "count": len(tracks), "tracks": tracks})
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	au, err := s.lib.OpenAudio(r.PathValue("id"))
	if err != nil {
		if errors.Is(err, library.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "track not found")
		} else {
			s.log.Warn("open audio", "err", err)
			writeErr(w, http.StatusInternalServerError, "cannot open track")
		}
		return
	}
	defer au.Close()
	if au.MIME != "" {
		w.Header().Set("Content-Type", au.MIME)
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, au.Name, au.ModTime, au.Content)
}

func (s *Server) handleCover(w http.ResponseWriter, r *http.Request) {
	size := 0
	if v := r.URL.Query().Get("size"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 2048 {
			writeErr(w, http.StatusBadRequest, "size must be 0..2048")
			return
		}
		size = n
	}
	data, mime, err := s.lib.Cover(r.PathValue("id"), size)
	if err != nil {
		if errors.Is(err, library.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "track not found")
		} else {
			writeErr(w, http.StatusInternalServerError, "cannot read cover")
		}
		return
	}
	if mime == "" {
		mime = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(data)
}

func (s *Server) handlePlay(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	st, err := s.pl.Play(body.ID)
	if err != nil {
		s.playerErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleSeek(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Position *float64 `json:"position"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if body.Position == nil || !finite(*body.Position) {
		writeErr(w, http.StatusBadRequest, "position (seconds) required")
		return
	}
	writeJSON(w, http.StatusOK, s.pl.Seek(*body.Position))
}

func (s *Server) handleVolume(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Volume *float64 `json:"volume"`
		Delta  *float64 `json:"delta"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	switch {
	case body.Volume != nil && finite(*body.Volume):
		writeJSON(w, http.StatusOK, s.pl.SetVolume(*body.Volume))
	case body.Delta != nil && finite(*body.Delta):
		writeJSON(w, http.StatusOK, s.pl.AdjustVolume(*body.Delta))
	default:
		writeErr(w, http.StatusBadRequest, "volume (0..1) or delta required")
	}
}

// handleGesturePost lets gesture sources that cannot hold a WebSocket open
// (shell scripts, simple HTTP clients) inject cursor and gesture events.
func (s *Server) handleGesturePost(w http.ResponseWriter, r *http.Request) {
	var m inbound
	if !decodeBody(w, r, &m) {
		return
	}
	out, err := m.sanitize()
	if err != nil {
		writeErr(w, http.StatusBadRequest, `expected {"type":"cursor","x":..,"y":..} or {"type":"gesture","name":".."}`)
		return
	}
	s.hub.broadcastJSON(out, nil, out.Type == "cursor")
	w.WriteHeader(http.StatusAccepted)
}

// -------------------------------------------------------------- websocket

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := ws.Upgrade(w, r, s.originAllowed, 64<<10)
	if err != nil {
		return // Upgrade already wrote the HTTP error
	}
	conn.SetReadTimeout(70 * time.Second)
	c := s.hub.add(conn)
	defer s.hub.remove(c)
	s.log.Info("client connected", "id", c.id, "remote", conn.RemoteAddr().String(), "clients", s.hub.Count())
	defer func() { s.log.Info("client disconnected", "id", c.id) }()

	c.sendJSON(map[string]any{"type": "hello", "version": s.cfg.Version, "clientId": c.id})
	c.sendJSON(map[string]any{"type": "state", "state": s.pl.State()})
	go c.writeLoop()

	for {
		op, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if op != ws.OpText {
			continue
		}
		s.handleMessage(c, data)
	}
}

func (s *Server) handleMessage(c *client, data []byte) {
	var m inbound
	if err := json.Unmarshal(data, &m); err != nil {
		c.sendJSON(map[string]string{"type": "error", "message": "invalid JSON"})
		return
	}
	switch m.Type {
	case "cursor", "gesture":
		out, err := m.sanitize()
		if err != nil {
			c.sendJSON(map[string]string{"type": "error", "message": "invalid " + m.Type + " message"})
			return
		}
		s.hub.broadcastJSON(out, c, out.Type == "cursor")
	case "cmd":
		if err := s.execCmd(&m); err != nil {
			c.sendJSON(map[string]string{"type": "error", "message": err.Error()})
		}
	case "progress":
		if m.Position != nil && m.Duration != nil {
			s.pl.Progress(m.TrackID, *m.Position, *m.Duration)
		}
	case "ping":
		c.sendJSON(map[string]string{"type": "pong"})
	default:
		c.sendJSON(map[string]string{"type": "error", "message": "unknown message type"})
	}
}

// execCmd runs a playback command received over the WebSocket.
func (s *Server) execCmd(m *inbound) error {
	var err error
	switch m.Action {
	case "play":
		_, err = s.pl.Play(m.ID)
	case "pause":
		s.pl.Pause()
	case "resume":
		_, err = s.pl.Resume()
	case "toggle":
		_, err = s.pl.Toggle()
	case "next":
		_, err = s.pl.Next()
	case "prev":
		_, err = s.pl.Prev()
	case "ended":
		_, err = s.pl.Ended(m.ID)
	case "seek":
		if m.Position == nil || !finite(*m.Position) {
			return errors.New("seek needs position")
		}
		s.pl.Seek(*m.Position)
	case "volume":
		switch {
		case m.Volume != nil && finite(*m.Volume):
			s.pl.SetVolume(*m.Volume)
		case m.Delta != nil && finite(*m.Delta):
			s.pl.AdjustVolume(*m.Delta)
		default:
			return errors.New("volume needs volume or delta")
		}
	default:
		return errors.New("unknown action")
	}
	return err
}
