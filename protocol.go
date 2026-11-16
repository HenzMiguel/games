package pong

import "encoding/json"

// Message types exchanged over the WebRTC data channel.
const (
	msgState      = "state"       // host -> guest: full game state
	msgInput      = "input"       // guest -> host: paddle direction
	msgStart      = "start"       // host -> guest: (re)start the match
	msgEnd        = "end"         // host -> guest: match over
	msgRematch    = "rematch"     // guest -> host: request rematch
	msgPeerJoined = "peer_joined" // server -> host: opponent connected
	msgPeerLeft   = "peer_left"   // server -> remaining peer
)

const winScore = 3

// stateMsg carries host-authoritative data. The guest's own paddle (P2)
// is intentionally excluded: each player is authoritative over their own
// paddle, so the guest never waits a round trip to see it move.
type stateMsg struct {
	Type string  `json:"type"`
	BX   float64 `json:"bx"`
	BY   float64 `json:"by"`
	P1   float64 `json:"p1"`
	S1   int     `json:"s1"`
	S2   int     `json:"s2"`
}

// inputMsg carries the guest's absolute paddle position.
type inputMsg struct {
	Type string  `json:"type"`
	Y    float64 `json:"y"`
}

type simpleMsg struct {
	Type string `json:"type"`
}

type endMsg struct {
	Type   string `json:"type"`
	Winner int    `json:"winner"` // 1 or 2
}

func marshalMsg(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func typeOf(raw string) string {
	var m simpleMsg
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return ""
	}
	return m.Type
}
