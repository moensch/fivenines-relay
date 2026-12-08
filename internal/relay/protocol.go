package relay

// Wire protocol: one JSON object per WebSocket text frame, always with a "type".
// See README.md ("Protocol") for the full description.

// Frames a phone sends to the relay.
const (
	TypeSend  = "send"  // {"type":"send","to":["p2"],"data":"<base64>"}
	TypeLeave = "leave" // {"type":"leave"}: leave for good (host: closes the room)
)

// Frames the relay sends to a phone.
const (
	TypeWelcome = "welcome" // first frame after connecting
	TypeJoined  = "joined"  // a player (re)joined the room
	TypeLeft    = "left"    // a player's socket is gone (reason "dropped") or they left for good (reason "left")
	TypeMsg     = "msg"     // a message from another player
	TypeClosed  = "closed"  // the room is gone (host left, or host didn't come back in time); socket closes next
	TypeError   = "error"   // something is wrong; socket closes next unless the code is "bad_frame"
)

// Reasons in "left" and "closed" frames.
const (
	ReasonDropped     = "dropped"      // socket closed without a goodbye (lock screen, network)
	ReasonLeft        = "left"         // the player sent "leave"
	ReasonReplaced    = "replaced"     // the same player id connected again
	ReasonHostLeft    = "host_left"    // closed: host sent "leave"
	ReasonHostTimeout = "host_timeout" // closed: host stayed away longer than the grace period
	ReasonShutdown    = "shutdown"     // closed: the relay is stopping
)

// Error codes in "error" frames.
const (
	ErrNoRoom     = "no_room"     // client joined a room that doesn't exist
	ErrRoomTaken  = "room_taken"  // host tried to create a room another host owns
	ErrRoomFull   = "room_full"   // too many players
	ErrTooMany    = "too_many"    // too many rooms on this relay
	ErrBadRequest = "bad_request" // missing/invalid room or player
	ErrBadFrame   = "bad_frame"   // a frame the relay couldn't read; the socket stays open
	ErrReplaced   = "replaced"    // the same player id connected again; this socket closes
)

// Frame is every frame in both directions; unused fields are omitted.
type Frame struct {
	Type string `json:"type"`

	// send / msg: opaque app payload, base64 in JSON (what Swift's JSONEncoder does with Data).
	To   []string `json:"to,omitempty"`
	From string   `json:"from,omitempty"`
	Data []byte   `json:"data,omitempty"`

	// welcome
	Room  string   `json:"room,omitempty"`
	Me    string   `json:"me,omitempty"`
	Host  string   `json:"host,omitempty"`
	Peers []string `json:"peers,omitempty"`

	// joined / left
	Player string `json:"player,omitempty"`

	// left / closed
	Reason string `json:"reason,omitempty"`

	// error
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// WebSocket close codes (4000–4999 are free for applications).
const (
	CloseRejected = 4000 // the welcome failed; the error frame says why
	CloseClosed   = 4001 // the room closed
	CloseReplaced = 4002 // the same player id connected again
	CloseSlow     = 4003 // the phone didn't read fast enough; its outbox overflowed
)
