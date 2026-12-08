package relay

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const testSecret = "s3cret"

func startServer(t *testing.T, cfg Config) (*httptest.Server, *Hub) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	hub := NewHub(cfg, log)
	srv := NewServer(hub, testSecret, log)
	srv.PingEvery = 200 * time.Millisecond
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return ts, hub
}

type client struct {
	t  *testing.T
	ws *websocket.Conn
}

func dial(t *testing.T, ts *httptest.Server, room, player, role, secret string) (*client, *http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	u := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?room=" + room + "&player=" + player
	if role != "" {
		u += "&role=" + role
	}
	h := http.Header{}
	if secret != "" {
		h.Set("Authorization", "Bearer "+secret)
	}
	ws, resp, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		return nil, resp, err
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	return &client{t, ws}, resp, nil
}

func mustDial(t *testing.T, ts *httptest.Server, room, player, role string) *client {
	t.Helper()
	c, _, err := dial(t, ts, room, player, role, testSecret)
	if err != nil {
		t.Fatalf("dial %s: %v", player, err)
	}
	return c
}

func (c *client) send(f Frame) {
	c.t.Helper()
	b, _ := json.Marshal(f)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.ws.Write(ctx, websocket.MessageText, b); err != nil {
		c.t.Fatalf("write: %v", err)
	}
}

func (c *client) read() (Frame, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, b, err := c.ws.Read(ctx)
	if err != nil {
		return Frame{}, err
	}
	var f Frame
	if err := json.Unmarshal(b, &f); err != nil {
		c.t.Fatalf("bad frame %q: %v", b, err)
	}
	return f, nil
}

func (c *client) expect(typ string) Frame {
	c.t.Helper()
	f, err := c.read()
	if err != nil {
		c.t.Fatalf("waiting for %s: %v", typ, err)
	}
	if f.Type != typ {
		c.t.Fatalf("got %+v, want type %s", f, typ)
	}
	return f
}

// expectClose reads until the socket closes and returns the close code.
func (c *client) expectClose() websocket.StatusCode {
	c.t.Helper()
	for {
		_, err := c.read()
		if err != nil {
			return websocket.CloseStatus(err)
		}
	}
}

func TestE2EMessagesBothWays(t *testing.T) {
	ts, _ := startServer(t, DefaultConfig)
	host := mustDial(t, ts, "ORIGIN-123", "host1", "host")
	if w := host.expect(TypeWelcome); w.Host != "host1" || len(w.Peers) != 0 {
		t.Fatalf("host welcome: %+v", w)
	}
	a := mustDial(t, ts, "origin-123", "a", "")
	if w := a.expect(TypeWelcome); w.Room != "ORIGIN-123" || w.Host != "host1" || len(w.Peers) != 1 {
		t.Fatalf("client welcome: %+v", w)
	}
	if j := host.expect(TypeJoined); j.Player != "a" {
		t.Fatalf("joined: %+v", j)
	}

	payload := []byte(`{"type":"hello","name":"Ana"}`)
	a.send(Frame{Type: TypeSend, To: []string{"host1"}, Data: payload})
	if m := host.expect(TypeMsg); m.From != "a" || string(m.Data) != string(payload) {
		t.Fatalf("host got %+v", m)
	}
	// Order is kept per sender.
	for i := range 50 {
		host.send(Frame{Type: TypeSend, To: []string{"a"}, Data: []byte{byte(i)}})
	}
	for i := range 50 {
		if m := a.expect(TypeMsg); m.Data[0] != byte(i) {
			t.Fatalf("message %d out of order: %v", i, m.Data)
		}
	}
}

func TestE2EAuth(t *testing.T) {
	ts, _ := startServer(t, DefaultConfig)
	for _, secret := range []string{"", "wrong"} {
		_, resp, err := dial(t, ts, "R", "h", "host", secret)
		if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("secret %q: want 401, got err=%v resp=%v", secret, err, resp)
		}
	}
}

func TestE2EJoinRefused(t *testing.T) {
	ts, _ := startServer(t, DefaultConfig)
	c := mustDial(t, ts, "NOPE", "a", "")
	if e := c.expect(TypeError); e.Code != ErrNoRoom {
		t.Fatalf("error: %+v", e)
	}
	if code := c.expectClose(); code != CloseRejected {
		t.Fatalf("close code %d, want %d", code, CloseRejected)
	}
}

func TestE2EBadFrameKeepsSocket(t *testing.T) {
	ts, _ := startServer(t, DefaultConfig)
	h := mustDial(t, ts, "R", "h", "host")
	h.expect(TypeWelcome)
	ctx := context.Background()
	_ = h.ws.Write(ctx, websocket.MessageText, []byte("not json"))
	if e := h.expect(TypeError); e.Code != ErrBadFrame {
		t.Fatalf("error: %+v", e)
	}
	h.send(Frame{Type: "dance"})
	h.expect(TypeError)
	a := mustDial(t, ts, "R", "a", "")
	a.expect(TypeWelcome)
	h.expect(TypeJoined)
}

func TestE2EDropRejoinAndHostLeave(t *testing.T) {
	ts, hub := startServer(t, DefaultConfig)
	h := mustDial(t, ts, "R", "h", "host")
	h.expect(TypeWelcome)
	a := mustDial(t, ts, "R", "a", "")
	a.expect(TypeWelcome)
	h.expect(TypeJoined)

	// Socket drops without a goodbye (phone locked).
	_ = a.ws.CloseNow()
	if l := h.expect(TypeLeft); l.Player != "a" || l.Reason != ReasonDropped {
		t.Fatalf("left: %+v", l)
	}
	a = mustDial(t, ts, "R", "a", "")
	a.expect(TypeWelcome)
	if j := h.expect(TypeJoined); j.Player != "a" {
		t.Fatalf("rejoin: %+v", j)
	}

	// Host taps ✕: the room closes for everyone.
	h.send(Frame{Type: TypeLeave})
	if c := a.expect(TypeClosed); c.Reason != ReasonHostLeft {
		t.Fatalf("closed: %+v", c)
	}
	if code := a.expectClose(); code != CloseClosed {
		t.Fatalf("close code %d", code)
	}
	if code := h.expectClose(); code != websocket.StatusNormalClosure {
		t.Fatalf("host close code %d", code)
	}
	waitFor(t, func() bool { r, p := hub.Stats(); return r == 0 && p == 0 })
}

func TestE2EReplacedSocket(t *testing.T) {
	ts, _ := startServer(t, DefaultConfig)
	h := mustDial(t, ts, "R", "h", "host")
	h.expect(TypeWelcome)
	a1 := mustDial(t, ts, "R", "a", "")
	a1.expect(TypeWelcome)
	h.expect(TypeJoined)

	a2 := mustDial(t, ts, "R", "a", "")
	a2.expect(TypeWelcome)
	h.expect(TypeJoined)
	if e := a1.expect(TypeError); e.Code != ErrReplaced {
		t.Fatalf("old socket: %+v", e)
	}
	if code := a1.expectClose(); code != CloseReplaced {
		t.Fatalf("old close code %d", code)
	}
	// The old socket closing must not produce a "left" for the new one.
	h.send(Frame{Type: TypeSend, To: []string{"a"}, Data: []byte("ping")})
	if m := a2.expect(TypeMsg); string(m.Data) != "ping" {
		t.Fatalf("new socket got %+v", m)
	}
	a2.send(Frame{Type: TypeSend, To: []string{"h"}, Data: []byte("pong")})
	if m := h.expect(TypeMsg); string(m.Data) != "pong" {
		t.Fatalf("host got %+v (a stale 'left' would show up here)", m)
	}
}

func TestE2EHostGraceTimeout(t *testing.T) {
	ts, _ := startServer(t, Config{HostGrace: 300 * time.Millisecond, MaxPlayers: 8, MaxRooms: 10})
	h := mustDial(t, ts, "R", "h", "host")
	h.expect(TypeWelcome)
	a := mustDial(t, ts, "R", "a", "")
	a.expect(TypeWelcome)
	_ = h.ws.CloseNow()
	if l := a.expect(TypeLeft); l.Player != "h" {
		t.Fatalf("left: %+v", l)
	}
	if c := a.expect(TypeClosed); c.Reason != ReasonHostTimeout {
		t.Fatalf("closed: %+v", c)
	}
}

func TestHealthz(t *testing.T) {
	ts, _ := startServer(t, DefaultConfig)
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		OK    bool `json:"ok"`
		Rooms int  `json:"rooms"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || !body.OK {
		t.Fatalf("healthz: %v %+v", err, body)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
