package relay

import (
	"io"
	"log/slog"
	"reflect"
	"testing"
	"time"
)

type fakePeer struct {
	frames    []Frame
	closed    bool
	closeCode int
	full      bool // outbox overflow
}

func (p *fakePeer) Deliver(f Frame) bool {
	if p.full {
		return false
	}
	p.frames = append(p.frames, f)
	return true
}

func (p *fakePeer) Close(code int, _ string) {
	if !p.closed {
		p.closed, p.closeCode = true, code
	}
}

// take returns and clears the frames received so far.
func (p *fakePeer) take() []Frame {
	f := p.frames
	p.frames = nil
	return f
}

type fakeTimer struct {
	f       func()
	stopped bool
}

func (t *fakeTimer) Stop() bool { t.stopped = true; return true }

type fixture struct {
	t      *testing.T
	hub    *Hub
	timers []*fakeTimer
}

func newFixture(t *testing.T, cfg Config) *fixture {
	fx := &fixture{t: t, hub: NewHub(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))}
	fx.hub.AfterFunc = func(_ time.Duration, f func()) Timer {
		tm := &fakeTimer{f: f}
		fx.timers = append(fx.timers, tm)
		return tm
	}
	return fx
}

func (fx *fixture) join(room, player string, host bool) (*Member, *fakePeer) {
	fx.t.Helper()
	p := &fakePeer{}
	m, err := fx.hub.Join(room, player, host, p)
	if err != nil {
		fx.t.Fatalf("join %s/%s: %v", room, player, err)
	}
	return m, p
}

func (fx *fixture) joinErr(room, player string, host bool) string {
	fx.t.Helper()
	_, err := fx.hub.Join(room, player, host, &fakePeer{})
	if err == nil {
		fx.t.Fatalf("join %s/%s: want an error", room, player)
	}
	return err.Code
}

func expect(t *testing.T, got []Frame, want ...Frame) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("frames\n got: %+v\nwant: %+v", got, want)
	}
}

func TestHostCreatesClientsJoin(t *testing.T) {
	fx := newFixture(t, DefaultConfig)
	_, hp := fx.join("origin-123", "host1", true)
	expect(t, hp.take(), Frame{Type: TypeWelcome, Room: "ORIGIN-123", Me: "host1", Host: "host1", Peers: []string{}})

	_, ap := fx.join("ORIGIN-123", "a", false)
	expect(t, ap.take(), Frame{Type: TypeWelcome, Room: "ORIGIN-123", Me: "a", Host: "host1", Peers: []string{"host1"}})
	expect(t, hp.take(), Frame{Type: TypeJoined, Player: "a"})

	_, bp := fx.join(" origin-123 ", "b", false)
	expect(t, bp.take(), Frame{Type: TypeWelcome, Room: "ORIGIN-123", Me: "b", Host: "host1", Peers: []string{"a", "host1"}})
	expect(t, hp.take(), Frame{Type: TypeJoined, Player: "b"})
	expect(t, ap.take(), Frame{Type: TypeJoined, Player: "b"})
}

func TestJoinErrors(t *testing.T) {
	fx := newFixture(t, Config{HostGrace: time.Minute, MaxPlayers: 2, MaxRooms: 1})
	if c := fx.joinErr("R1", "a", false); c != ErrNoRoom {
		t.Errorf("client into missing room: %s", c)
	}
	if c := fx.joinErr("bad code!", "a", true); c != ErrBadRequest {
		t.Errorf("bad room code: %s", c)
	}
	if c := fx.joinErr("R1", "", true); c != ErrBadRequest {
		t.Errorf("empty player: %s", c)
	}
	fx.join("R1", "h", true)
	if c := fx.joinErr("R1", "other", true); c != ErrRoomTaken {
		t.Errorf("second host: %s", c)
	}
	if c := fx.joinErr("R2", "h2", true); c != ErrTooMany {
		t.Errorf("too many rooms: %s", c)
	}
	fx.join("R1", "a", false)
	if c := fx.joinErr("R1", "b", false); c != ErrRoomFull {
		t.Errorf("full room: %s", c)
	}
}

func TestSendForwardsToTargetsOnly(t *testing.T) {
	fx := newFixture(t, DefaultConfig)
	h, hp := fx.join("R", "h", true)
	a, ap := fx.join("R", "a", false)
	_, bp := fx.join("R", "b", false)
	hp.take()
	ap.take()
	bp.take()

	fx.hub.Send(h, []string{"a", "h", "nobody"}, []byte(`{"k":1}`))
	expect(t, ap.take(), Frame{Type: TypeMsg, From: "h", Data: []byte(`{"k":1}`)})
	expect(t, bp.take())
	expect(t, hp.take()) // never echoed back

	fx.hub.Send(a, []string{"h", "b"}, []byte("x"))
	expect(t, hp.take(), Frame{Type: TypeMsg, From: "a", Data: []byte("x")})
	expect(t, bp.take(), Frame{Type: TypeMsg, From: "a", Data: []byte("x")})
}

func TestClientDropAndRejoin(t *testing.T) {
	fx := newFixture(t, DefaultConfig)
	_, hp := fx.join("R", "h", true)
	a, _ := fx.join("R", "a", false)
	hp.take()

	fx.hub.Leave(a, false)
	expect(t, hp.take(), Frame{Type: TypeLeft, Player: "a", Reason: ReasonDropped})
	fx.hub.Send(a, []string{"h"}, []byte("late")) // the old socket is gone: ignored
	expect(t, hp.take())

	_, ap2 := fx.join("R", "a", false)
	expect(t, hp.take(), Frame{Type: TypeJoined, Player: "a"})
	expect(t, ap2.take(), Frame{Type: TypeWelcome, Room: "R", Me: "a", Host: "h", Peers: []string{"h"}})
}

func TestSameIDReplacesStaleSocket(t *testing.T) {
	fx := newFixture(t, DefaultConfig)
	h, hp := fx.join("R", "h", true)
	a1, ap1 := fx.join("R", "a", false)
	hp.take()
	ap1.take()

	a2, ap2 := fx.join("R", "a", false) // back from the lock screen before the old socket died
	expect(t, ap1.take(), Frame{Type: TypeError, Code: ErrReplaced, Message: "connected again elsewhere"})
	if !ap1.closed || ap1.closeCode != CloseReplaced {
		t.Fatalf("old socket not closed with CloseReplaced: %+v", ap1)
	}
	expect(t, hp.take(), Frame{Type: TypeJoined, Player: "a"})

	// The old socket's read loop ends later: that must not remove the new one.
	fx.hub.Leave(a1, false)
	expect(t, hp.take())
	fx.hub.Send(h, []string{"a"}, []byte("hi"))
	expect(t, ap2.take()[1:], Frame{Type: TypeMsg, From: "h", Data: []byte("hi")})
	fx.hub.Send(a2, []string{"h"}, []byte("yo"))
	expect(t, hp.take(), Frame{Type: TypeMsg, From: "a", Data: []byte("yo")})
}

func TestClientLeavesForGood(t *testing.T) {
	fx := newFixture(t, DefaultConfig)
	_, hp := fx.join("R", "h", true)
	a, _ := fx.join("R", "a", false)
	hp.take()
	fx.hub.Leave(a, true)
	fx.hub.Leave(a, false) // the socket closing afterwards: no second event
	expect(t, hp.take(), Frame{Type: TypeLeft, Player: "a", Reason: ReasonLeft})
}

func TestHostLeavesClosesRoom(t *testing.T) {
	fx := newFixture(t, DefaultConfig)
	h, _ := fx.join("R", "h", true)
	_, ap := fx.join("R", "a", false)
	ap.take()

	fx.hub.Leave(h, true)
	expect(t, ap.take(), Frame{Type: TypeClosed, Reason: ReasonHostLeft})
	if !ap.closed || ap.closeCode != CloseClosed {
		t.Fatalf("client not closed: %+v", ap)
	}
	if rooms, _ := fx.hub.Stats(); rooms != 0 {
		t.Fatalf("rooms = %d, want 0", rooms)
	}
	if c := fx.joinErr("R", "a", false); c != ErrNoRoom {
		t.Fatalf("join after close: %s", c)
	}
}

func TestHostDropsAndReturnsInTime(t *testing.T) {
	fx := newFixture(t, DefaultConfig)
	h, _ := fx.join("R", "h", true)
	_, ap := fx.join("R", "a", false)
	ap.take()

	fx.hub.Leave(h, false)
	expect(t, ap.take(), Frame{Type: TypeLeft, Player: "h", Reason: ReasonDropped})
	if len(fx.timers) != 1 {
		t.Fatalf("timers = %d, want 1", len(fx.timers))
	}

	// Clients can still (re)join while the host is away.
	_, bp := fx.join("R", "b", false)
	expect(t, bp.take(), Frame{Type: TypeWelcome, Room: "R", Me: "b", Host: "h", Peers: []string{"a"}})
	ap.take()

	_, hp2 := fx.join("R", "h", false) // role doesn't matter: the id is the room's host
	expect(t, hp2.take(), Frame{Type: TypeWelcome, Room: "R", Me: "h", Host: "h", Peers: []string{"a", "b"}})
	expect(t, ap.take(), Frame{Type: TypeJoined, Player: "h"})
	if !fx.timers[0].stopped {
		t.Fatal("grace timer not stopped")
	}
	fx.timers[0].f() // fires anyway (raced with Stop): must do nothing
	if rooms, _ := fx.hub.Stats(); rooms != 1 {
		t.Fatalf("room closed after host came back")
	}
}

func TestHostDropsAndTimesOut(t *testing.T) {
	fx := newFixture(t, DefaultConfig)
	h, _ := fx.join("R", "h", true)
	_, ap := fx.join("R", "a", false)
	ap.take()
	fx.hub.Leave(h, false)
	ap.take()

	fx.timers[0].f()
	expect(t, ap.take(), Frame{Type: TypeClosed, Reason: ReasonHostTimeout})
	if rooms, _ := fx.hub.Stats(); rooms != 0 {
		t.Fatalf("rooms = %d, want 0", rooms)
	}
}

func TestNoGraceClosesAtOnce(t *testing.T) {
	fx := newFixture(t, Config{HostGrace: 0, MaxPlayers: 8, MaxRooms: 10})
	h, _ := fx.join("R", "h", true)
	_, ap := fx.join("R", "a", false)
	ap.take()
	fx.hub.Leave(h, false)
	expect(t, ap.take(), Frame{Type: TypeClosed, Reason: ReasonHostTimeout})
}

func TestSlowPeerIsDropped(t *testing.T) {
	fx := newFixture(t, DefaultConfig)
	h, _ := fx.join("R", "h", true)
	_, ap := fx.join("R", "a", false)
	ap.full = true
	fx.hub.Send(h, []string{"a"}, []byte("x"))
	if !ap.closed || ap.closeCode != CloseSlow {
		t.Fatalf("slow peer not closed: %+v", ap)
	}
}

func TestCloseAll(t *testing.T) {
	fx := newFixture(t, DefaultConfig)
	_, hp := fx.join("R1", "h1", true)
	_, h2 := fx.join("R2", "h2", true)
	hp.take()
	h2.take()
	fx.hub.Close()
	expect(t, hp.take(), Frame{Type: TypeClosed, Reason: ReasonShutdown})
	expect(t, h2.take(), Frame{Type: TypeClosed, Reason: ReasonShutdown})
}
