// Package ws is a small, dependency-free RFC 6455 WebSocket server
// implementation. It supports exactly what HandTune needs: the opening
// handshake, text/binary messages (including fragmented ones), ping/pong and
// close. It does not implement extensions or sub-protocols.
package ws

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Message opcodes.
const (
	OpText   = 0x1
	OpBinary = 0x2
	OpClose  = 0x8
	OpPing   = 0x9
	OpPong   = 0xA
)

const guid = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

var (
	// ErrClosed is returned by ReadMessage once the peer has closed the connection.
	ErrClosed = errors.New("ws: connection closed")
	// ErrTooLarge is returned when a message exceeds the configured limit.
	ErrTooLarge = errors.New("ws: message too large")
	// ErrProtocol is returned for malformed frames.
	ErrProtocol = errors.New("ws: protocol error")
)

// Conn is a server-side WebSocket connection. ReadMessage must be called from
// a single goroutine; WriteMessage is safe for concurrent use.
type Conn struct {
	c       net.Conn
	br      *bufio.Reader
	wmu     sync.Mutex
	maxMsg  int64
	wtimout time.Duration
	rtimout time.Duration
}

// Upgrade performs the opening handshake. checkOrigin may be nil, in which case
// every origin is accepted.
func Upgrade(w http.ResponseWriter, r *http.Request, checkOrigin func(*http.Request) bool, maxMessage int64) (*Conn, error) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return nil, errors.New("ws: bad method")
	}
	if !headerContains(r.Header, "Connection", "upgrade") || !headerContains(r.Header, "Upgrade", "websocket") {
		http.Error(w, "expected websocket upgrade", http.StatusBadRequest)
		return nil, errors.New("ws: not an upgrade request")
	}
	if r.Header.Get("Sec-WebSocket-Version") != "13" {
		w.Header().Set("Sec-WebSocket-Version", "13")
		http.Error(w, "unsupported websocket version", http.StatusBadRequest)
		return nil, errors.New("ws: bad version")
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if raw, err := base64.StdEncoding.DecodeString(key); err != nil || len(raw) != 16 {
		http.Error(w, "bad Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, errors.New("ws: bad key")
	}
	if checkOrigin != nil && !checkOrigin(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return nil, errors.New("ws: origin rejected")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket unsupported", http.StatusInternalServerError)
		return nil, errors.New("ws: response writer cannot hijack")
	}
	nc, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	_ = nc.SetDeadline(time.Time{})

	sum := sha1.Sum([]byte(key + guid))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	_ = nc.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := nc.Write([]byte(resp)); err != nil {
		_ = nc.Close()
		return nil, err
	}
	_ = nc.SetWriteDeadline(time.Time{})

	if maxMessage <= 0 {
		maxMessage = 1 << 20
	}
	return &Conn{c: nc, br: rw.Reader, maxMsg: maxMessage, wtimout: 10 * time.Second}, nil
}

func headerContains(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

// SetReadTimeout makes ReadMessage fail if no frame (including pings and
// pongs) arrives within d. Zero disables the timeout.
func (c *Conn) SetReadTimeout(d time.Duration) { c.rtimout = d }

// RemoteAddr returns the peer address.
func (c *Conn) RemoteAddr() net.Addr { return c.c.RemoteAddr() }

// Close closes the underlying connection without a closing handshake.
func (c *Conn) Close() error { return c.c.Close() }

// ReadMessage returns the next complete data message. Control frames are
// handled internally. After the peer closes, it returns ErrClosed.
func (c *Conn) ReadMessage() (op int, data []byte, err error) {
	var (
		msg      []byte
		msgOp    int
		inFrag   bool
		hdr      [8]byte
		maskKey  [4]byte
		maxBytes = c.maxMsg
	)
	for {
		if c.rtimout > 0 {
			_ = c.c.SetReadDeadline(time.Now().Add(c.rtimout))
		}
		if _, err = io.ReadFull(c.br, hdr[:2]); err != nil {
			return 0, nil, err
		}
		fin := hdr[0]&0x80 != 0
		if hdr[0]&0x70 != 0 { // RSV bits: no extensions negotiated
			_ = c.writeClose(1002)
			return 0, nil, ErrProtocol
		}
		opcode := int(hdr[0] & 0x0F)
		masked := hdr[1]&0x80 != 0
		plen := int64(hdr[1] & 0x7F)
		switch plen {
		case 126:
			if _, err = io.ReadFull(c.br, hdr[:2]); err != nil {
				return 0, nil, err
			}
			plen = int64(binary.BigEndian.Uint16(hdr[:2]))
		case 127:
			if _, err = io.ReadFull(c.br, hdr[:8]); err != nil {
				return 0, nil, err
			}
			u := binary.BigEndian.Uint64(hdr[:8])
			if u>>63 != 0 {
				_ = c.writeClose(1002)
				return 0, nil, ErrProtocol
			}
			plen = int64(u)
		}
		isControl := opcode&0x8 != 0
		if isControl && (!fin || plen > 125) {
			_ = c.writeClose(1002)
			return 0, nil, ErrProtocol
		}
		if plen > maxBytes || int64(len(msg))+plen > maxBytes {
			_ = c.writeClose(1009)
			return 0, nil, ErrTooLarge
		}
		if masked {
			if _, err = io.ReadFull(c.br, maskKey[:]); err != nil {
				return 0, nil, err
			}
		}
		payload := make([]byte, plen)
		if _, err = io.ReadFull(c.br, payload); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= maskKey[i&3]
			}
		}

		switch opcode {
		case 0x0: // continuation
			if !inFrag {
				_ = c.writeClose(1002)
				return 0, nil, ErrProtocol
			}
			msg = append(msg, payload...)
		case OpText, OpBinary:
			if inFrag {
				_ = c.writeClose(1002)
				return 0, nil, ErrProtocol
			}
			msgOp = opcode
			msg = payload
			inFrag = !fin
		case OpPing:
			if err = c.WriteMessage(OpPong, payload); err != nil {
				return 0, nil, err
			}
			continue
		case OpPong:
			continue
		case OpClose:
			_ = c.writeClose(1000)
			return 0, nil, ErrClosed
		default:
			_ = c.writeClose(1002)
			return 0, nil, ErrProtocol
		}
		if fin {
			return msgOp, msg, nil
		}
	}
}

// WriteMessage sends a single unfragmented frame.
func (c *Conn) WriteMessage(op int, data []byte) error {
	var hdr [10]byte
	hdr[0] = 0x80 | byte(op)
	n := 2
	switch l := len(data); {
	case l <= 125:
		hdr[1] = byte(l)
	case l <= 0xFFFF:
		hdr[1] = 126
		binary.BigEndian.PutUint16(hdr[2:], uint16(l))
		n = 4
	default:
		hdr[1] = 127
		binary.BigEndian.PutUint64(hdr[2:], uint64(l))
		n = 10
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_ = c.c.SetWriteDeadline(time.Now().Add(c.wtimout))
	if _, err := c.c.Write(hdr[:n]); err != nil {
		return err
	}
	if len(data) > 0 {
		if _, err := c.c.Write(data); err != nil {
			return err
		}
	}
	return nil
}

func (c *Conn) writeClose(code uint16) error {
	var p [2]byte
	binary.BigEndian.PutUint16(p[:], code)
	return c.WriteMessage(OpClose, p[:])
}

// CloseGracefully sends a normal-closure frame and closes the connection.
func (c *Conn) CloseGracefully() error {
	_ = c.writeClose(1000)
	return c.c.Close()
}
