package relay

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	// MaxFrameBytes caps one incoming frame. Game messages are a few hundred bytes.
	MaxFrameBytes = 64 << 10
	outboxSize    = 256
	writeTimeout  = 10 * time.Second
	// PingEvery: WebSocket ping to notice dead sockets (phones on mobile data often vanish without a FIN).
	PingEvery = 10 * time.Second
)

// Server is the relay's HTTP handler: /ws (WebSocket), /healthz.
type Server struct {
	hub    *Hub
	secret string
	log    *slog.Logger
	mux    *http.ServeMux
	// PingEvery overrides the package default (tests).
	PingEvery time.Duration
}

// NewServer wires the hub to HTTP. An empty secret means no auth (local development only).
func NewServer(hub *Hub, secret string, log *slog.Logger) *Server {
	s := &Server{hub: hub, secret: secret, log: log, mux: http.NewServeMux(), PingEvery: PingEvery}
	s.mux.HandleFunc("GET /ws", s.handleWS)
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("Five Nines relay. Connect phones to /ws.\n"))
	})
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	rooms, players := s.hub.Stats()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "rooms": rooms, "players": players})
}

func (s *Server) authorized(r *http.Request) bool {
	if s.secret == "" {
		return true
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(got), []byte(s.secret)) == 1
}

// handleWS: GET /ws?room=ORIGIN-123&player=ab12cd34ef[&role=host], header "Authorization: Bearer <secret>".
func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		s.log.Warn("unauthorized", "remote", r.RemoteAddr)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	q := r.URL.Query()
	room, player, asHost := q.Get("room"), q.Get("player"), q.Get("role") == "host"

	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		s.log.Warn("websocket accept failed", "remote", r.RemoteAddr, "err", err)
		return
	}
	ws.SetReadLimit(MaxFrameBytes)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	c := newConn(ws, cancel)
	go c.writeLoop(ctx)

	m, jerr := s.hub.Join(room, player, asHost, c)
	if jerr != nil {
		s.log.Info("join refused", "room", room, "player", player, "host", asHost, "code", jerr.Code)
		c.Deliver(Frame{Type: TypeError, Code: jerr.Code, Message: jerr.Message})
		c.Close(CloseRejected, jerr.Code)
		<-c.done
		return
	}

	go s.pingLoop(ctx, ws)
	goodbye := s.readLoop(ctx, ws, c, m)
	s.hub.Leave(m, goodbye)
	if goodbye {
		c.Close(int(websocket.StatusNormalClosure), "bye")
	} else {
		c.Close(int(websocket.StatusGoingAway), "")
	}
	<-c.done
}

// readLoop reads frames until the socket ends; true if the player said "leave".
func (s *Server) readLoop(ctx context.Context, ws *websocket.Conn, c *conn, m *Member) bool {
	for {
		typ, b, err := ws.Read(ctx)
		if err != nil {
			if !errors.Is(err, context.Canceled) && websocket.CloseStatus(err) == -1 {
				s.log.Debug("read ended", "room", m.Room, "player", m.ID, "err", err)
			}
			return false
		}
		var f Frame
		if typ != websocket.MessageText || json.Unmarshal(b, &f) != nil {
			c.Deliver(Frame{Type: TypeError, Code: ErrBadFrame, Message: "expected a JSON text frame"})
			continue
		}
		switch f.Type {
		case TypeSend:
			s.hub.Send(m, f.To, f.Data)
		case TypeLeave:
			return true
		default:
			c.Deliver(Frame{Type: TypeError, Code: ErrBadFrame, Message: "unknown type " + f.Type})
		}
	}
}

func (s *Server) pingLoop(ctx context.Context, ws *websocket.Conn) {
	t := time.NewTicker(s.PingEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, s.PingEvery)
			err := ws.Ping(pctx)
			cancel()
			if err != nil {
				_ = ws.CloseNow() // the read loop ends and reports the drop
				return
			}
		}
	}
}

// conn is a Peer backed by a WebSocket. Frames go through a bounded outbox written by one
// goroutine, so the hub never blocks on a slow phone.
type conn struct {
	ws     *websocket.Conn
	cancel context.CancelFunc
	outbox chan Frame

	closeOnce sync.Once
	closing   chan struct{}
	code      websocket.StatusCode
	reason    string
	done      chan struct{} // closed when writeLoop has finished
}

func newConn(ws *websocket.Conn, cancel context.CancelFunc) *conn {
	return &conn{ws: ws, cancel: cancel, outbox: make(chan Frame, outboxSize),
		closing: make(chan struct{}), done: make(chan struct{})}
}

func (c *conn) Deliver(f Frame) bool {
	select {
	case <-c.closing:
		return true // already on its way out; nothing to report
	default:
	}
	select {
	case c.outbox <- f:
		return true
	default:
		return false
	}
}

func (c *conn) Close(code int, reason string) {
	c.closeOnce.Do(func() {
		c.code, c.reason = websocket.StatusCode(code), reason
		close(c.closing)
	})
}

func (c *conn) writeLoop(ctx context.Context) {
	defer close(c.done)
	defer c.cancel()
	for {
		select {
		case f := <-c.outbox:
			if c.write(ctx, f) != nil {
				_ = c.ws.CloseNow()
				return
			}
		case <-c.closing:
			// Flush what's queued (e.g. the "closed" or "error" frame), then close.
			for len(c.outbox) > 0 {
				if c.write(ctx, <-c.outbox) != nil {
					_ = c.ws.CloseNow()
					return
				}
			}
			_ = c.ws.Close(c.code, c.reason)
			return
		case <-ctx.Done():
			_ = c.ws.CloseNow()
			return
		}
	}
}

func (c *conn) write(ctx context.Context, f Frame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return c.ws.Write(wctx, websocket.MessageText, b)
}
