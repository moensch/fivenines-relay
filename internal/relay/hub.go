package relay

import (
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Peer is one phone's connection as the hub sees it. Both methods must not block:
// the hub calls them while holding its lock.
type Peer interface {
	// Deliver queues a frame for the phone. False means the outbox is full.
	Deliver(f Frame) bool
	// Close sends the close code to the phone and ends the connection (asynchronously).
	Close(code int, reason string)
}

// Config holds the relay's limits.
type Config struct {
	// HostGrace is how long a room stays open after the host's socket drops, so the host can rejoin.
	// 0 closes the room as soon as the host drops.
	HostGrace time.Duration
	// MaxPlayers per room, host included.
	MaxPlayers int
	// MaxRooms on this relay.
	MaxRooms int
}

// DefaultConfig is what the relay runs with unless flags say otherwise.
var DefaultConfig = Config{HostGrace: 2 * time.Minute, MaxPlayers: 8, MaxRooms: 1000}

// Timer is the part of *time.Timer the hub uses; tests swap in fakes.
type Timer interface{ Stop() bool }

// Hub owns all rooms. All state is behind one mutex: rooms are small and messages are tiny.
type Hub struct {
	cfg Config
	log *slog.Logger
	// AfterFunc starts the host-grace timer; replaceable in tests.
	AfterFunc func(d time.Duration, f func()) Timer

	mu    sync.Mutex
	rooms map[string]*room
}

type room struct {
	code      string
	host      string
	players   map[string]*Member
	hostTimer Timer // running while the host is away
	created   time.Time
	msgs      int // messages forwarded in this room
}

// Member is one connected player. Returned by Join, passed back to Send and Leave.
type Member struct {
	ID   string
	Room string
	Host bool
	peer Peer
	sent int // messages this socket sent
	gone bool
}

func NewHub(cfg Config, log *slog.Logger) *Hub {
	return &Hub{
		cfg:   cfg,
		log:   log,
		rooms: map[string]*room{},
		AfterFunc: func(d time.Duration, f func()) Timer {
			return time.AfterFunc(d, f)
		},
	}
}

var (
	roomRe   = regexp.MustCompile(`^[A-Z0-9-]{1,32}$`)
	playerRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

// NormalizeRoom upper-cases and trims a room code; "" if it isn't valid.
func NormalizeRoom(code string) string {
	c := strings.ToUpper(strings.TrimSpace(code))
	if !roomRe.MatchString(c) {
		return ""
	}
	return c
}

// ValidPlayer reports whether a player id is acceptable.
func ValidPlayer(id string) bool { return playerRe.MatchString(id) }

// JoinError is a refused join; Code is one of the Err* constants.
type JoinError struct{ Code, Message string }

func (e *JoinError) Error() string { return e.Code + ": " + e.Message }

// Join puts a player into a room. asHost creates the room (or takes it back after a drop).
// The player id that created a room is its host from then on, whichever role it rejoins with.
// The same id connecting again replaces the old socket (a phone back from the lock screen
// often reconnects before the relay notices the old socket is dead).
// On success the peer has already been sent its welcome and the room its "joined".
func (h *Hub) Join(code, player string, asHost bool, p Peer) (*Member, *JoinError) {
	code = NormalizeRoom(code)
	if code == "" {
		return nil, &JoinError{ErrBadRequest, "room code must be 1-32 letters, digits or dashes"}
	}
	if !ValidPlayer(player) {
		return nil, &JoinError{ErrBadRequest, "player id must be 1-64 letters, digits, '.', '_' or '-'"}
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	r := h.rooms[code]
	switch {
	case r == nil && !asHost:
		return nil, &JoinError{ErrNoRoom, "no game with code " + code}
	case r == nil:
		if len(h.rooms) >= h.cfg.MaxRooms {
			return nil, &JoinError{ErrTooMany, "the relay is full, try again later"}
		}
		r = &room{code: code, host: player, players: map[string]*Member{}, created: time.Now()}
		h.rooms[code] = r
		h.log.Info("room created", "room", code, "host", player)
	case asHost && r.host != player:
		return nil, &JoinError{ErrRoomTaken, "code " + code + " is in use by another game"}
	}

	old := r.players[player]
	if old == nil && len(r.players) >= h.cfg.MaxPlayers {
		return nil, &JoinError{ErrRoomFull, "the game is full"}
	}
	if old != nil {
		old.gone = true
		old.peer.Deliver(Frame{Type: TypeError, Code: ErrReplaced, Message: "connected again elsewhere"})
		old.peer.Close(CloseReplaced, ReasonReplaced)
		h.log.Info("player replaced", "room", code, "player", player, "sent", old.sent)
	}

	isHost := player == r.host
	if isHost && r.hostTimer != nil {
		r.hostTimer.Stop()
		r.hostTimer = nil
		h.log.Info("host back", "room", code, "host", player)
	}

	m := &Member{ID: player, Room: code, Host: isHost, peer: p}
	r.players[player] = m

	peers := r.others(player)
	p.Deliver(Frame{Type: TypeWelcome, Room: code, Me: player, Host: r.host, Peers: peers})
	for _, id := range peers {
		h.deliver(r, r.players[id], Frame{Type: TypeJoined, Player: player})
	}
	h.log.Info("joined", "room", code, "player", player, "host", isHost, "rejoin", old != nil, "players", len(r.players))
	return m, nil
}

// Send forwards app data from m to the listed players in its room. Unknown or absent targets
// are skipped (the app's heartbeats notice), and so is m itself (the app delivers to itself).
func (h *Hub) Send(m *Member, to []string, data []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.liveRoom(m)
	if r == nil {
		return
	}
	m.sent++
	r.msgs++
	for _, id := range to {
		if id == m.ID {
			continue
		}
		if t := r.players[id]; t != nil {
			h.deliver(r, t, Frame{Type: TypeMsg, From: m.ID, Data: data})
		}
	}
}

// Leave removes m from its room. goodbye = the player sent "leave" (✕ in the app): gone for good,
// and for the host that closes the room. Otherwise the socket dropped and the player may come back;
// a dropped host gets HostGrace to return before the room closes.
func (h *Hub) Leave(m *Member, goodbye bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.liveRoom(m)
	if r == nil {
		return
	}
	m.gone = true
	delete(r.players, m.ID)
	reason := ReasonDropped
	if goodbye {
		reason = ReasonLeft
	}
	h.log.Info("left", "room", r.code, "player", m.ID, "host", m.Host, "reason", reason, "sent", m.sent, "players", len(r.players))

	switch {
	case m.Host && goodbye:
		h.closeRoom(r, ReasonHostLeft)
		return
	case m.Host && h.cfg.HostGrace <= 0:
		h.closeRoom(r, ReasonHostTimeout)
		return
	case m.Host:
		r.hostTimer = h.AfterFunc(h.cfg.HostGrace, func() { h.hostTimeout(r) })
	}
	for _, p := range r.players {
		h.deliver(r, p, Frame{Type: TypeLeft, Player: m.ID, Reason: reason})
	}
}

func (h *Hub) hostTimeout(r *room) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rooms[r.code] != r || r.hostTimer == nil {
		return // host came back, or the room is already gone
	}
	if _, back := r.players[r.host]; back {
		return
	}
	h.closeRoom(r, ReasonHostTimeout)
}

// Close shuts every room (relay stopping).
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.rooms {
		h.closeRoom(r, ReasonShutdown)
	}
}

// Stats for /healthz.
func (h *Hub) Stats() (rooms, players int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.rooms {
		players += len(r.players)
	}
	return len(h.rooms), players
}

// closeRoom tells everyone left the room is gone and drops it. Caller holds h.mu.
func (h *Hub) closeRoom(r *room, reason string) {
	if r.hostTimer != nil {
		r.hostTimer.Stop()
		r.hostTimer = nil
	}
	for _, p := range r.players {
		p.gone = true
		p.peer.Deliver(Frame{Type: TypeClosed, Reason: reason})
		p.peer.Close(CloseClosed, reason)
	}
	delete(h.rooms, r.code)
	h.log.Info("room closed", "room", r.code, "reason", reason, "messages", r.msgs,
		"duration", time.Since(r.created).Round(time.Second).String())
}

// deliver sends a frame to one member; an overflowing outbox drops that socket.
// Its read loop then ends and calls Leave, so the room hears "left: dropped". Caller holds h.mu.
func (h *Hub) deliver(r *room, m *Member, f Frame) {
	if m.peer.Deliver(f) {
		return
	}
	h.log.Warn("outbox full, dropping socket", "room", r.code, "player", m.ID)
	m.peer.Close(CloseSlow, "too slow")
}

// liveRoom is m's room if m is still its current member. Caller holds h.mu.
func (h *Hub) liveRoom(m *Member) *room {
	if m == nil || m.gone {
		return nil
	}
	r := h.rooms[m.Room]
	if r == nil || r.players[m.ID] != m {
		return nil
	}
	return r
}

func (r *room) others(me string) []string {
	ids := make([]string, 0, len(r.players))
	for id := range r.players {
		if id != me {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}
