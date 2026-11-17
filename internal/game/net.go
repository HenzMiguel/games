package game

// Client side of the relayed WebRTC connection. The relay server
// (see server/) terminates one peer connection per client and forwards
// messages between the two peers in a room, preserving channel labels,
// so "ctrl" stays reliable/ordered and "game" stays
// unreliable/unordered end to end.
//
// pion/webrtc is used on every platform: natively it runs its own
// ICE/DTLS/SCTP stack, and on js/wasm its build-tagged implementation
// delegates to the browser's RTCPeerConnection — the only WebRTC stack
// with real network access inside a browser (Go's net package is a fake
// on js/wasm, so a pure-Go ICE could never send or receive a packet).

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
)

const (
	// connectTimeout bounds the wait for the data channels to open once
	// signaling is done.
	connectTimeout = 20 * time.Second
	// gatherTimeout bounds ICE candidate gathering (non-trickle ICE).
	gatherTimeout = 10 * time.Second
)

// Mirrored from the relay server (cmd/server/main.go).
type offerRequest struct {
	SDP    string `json:"sdp"`
	Room   string `json:"room"`
	Create bool   `json:"create"`
	Quick  bool   `json:"quick"`
}

type offerResponse struct {
	SDP   string `json:"sdp,omitempty"`
	Role  string `json:"role,omitempty"`
	Room  string `json:"room,omitempty"`
	Error string `json:"error,omitempty"`
}

// defaultSTUN is what makes a player outside the relay's LAN reachable: each
// peer gathers a reflexive (public) candidate and the two sides hole-punch to
// each other. Without it only host candidates exist, which are useless across
// NAT. PONG_STUN (comma separated URLs) replaces the list, e.g. to use a
// self-hosted STUN server.
var defaultSTUN = []string{
	"stun:stun.l.google.com:19302",
	"stun:stun1.l.google.com:19302",
}

// stunURLs returns the configured STUN servers.
func stunURLs() []string {
	if v := strings.TrimSpace(os.Getenv("PONG_STUN")); v != "" {
		var urls []string
		for _, u := range strings.Split(v, ",") {
			if u = strings.TrimSpace(u); u != "" {
				urls = append(urls, u)
			}
		}
		if len(urls) > 0 {
			return urls
		}
	}
	return defaultSTUN
}

// iceConfiguration is the peer connection settings used on every platform.
func iceConfiguration() webrtc.Configuration {
	return webrtc.Configuration{
		ICEServers: []webrtc.ICEServer{{URLs: stunURLs()}},
	}
}

// netConn owns the peer connection and both data channels. Incoming
// messages are queued and drained once per frame by the game loop, so
// all game state stays on the main goroutine.
type netConn struct {
	pc   *webrtc.PeerConnection
	ctrl *webrtc.DataChannel
	game *webrtc.DataChannel

	closed chan string
	once   sync.Once

	mu     sync.Mutex
	ctrlIn []string
	gameIn []string
}

// shutdown tears down the connection exactly once. A non-empty reason is
// delivered on the closed channel for the game loop to pick up; the
// channel is buffered, so this never blocks a callback goroutine.
func (n *netConn) shutdown(reason string) {
	n.once.Do(func() {
		if reason != "" {
			n.closed <- reason
		}
		_ = n.pc.Close()
	})
}

// close terminates the connection deliberately, without notifying anyone.
func (n *netConn) close() { n.shutdown("") }

// send queues a control message; false means it could not be queued.
func (n *netConn) send(s string) bool {
	return n.ctrl.SendText(s) == nil
}

// sendGame queues a state/input message on the lossy channel. Dropped
// packets are fine by design: the next frame carries fresh data.
func (n *netConn) sendGame(s string) {
	_ = n.game.SendText(s)
}

// recv drains the pending reliable messages.
func (n *netConn) recv() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	msgs := n.ctrlIn
	n.ctrlIn = nil
	return msgs
}

// recvGame drains the pending lossy-channel messages.
func (n *netConn) recvGame() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	msgs := n.gameIn
	n.gameIn = nil
	return msgs
}

// signalPost sends the SDP offer to the relay and returns its answer.
// quick asks the relay to pair us with another client looking for a game
// instead of using an explicit room.
func signalPost(sdp, room string, create, quick bool) (*offerResponse, error) {
	body, _ := json.Marshal(offerRequest{SDP: sdp, Room: room, Create: create, Quick: quick})
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Post(offerURL(), "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("relay unreachable: %w", err)
	}
	defer resp.Body.Close()

	var or offerResponse
	if err := json.NewDecoder(resp.Body).Decode(&or); err != nil {
		return nil, fmt.Errorf("bad relay response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		if or.Error != "" {
			return nil, errors.New(or.Error)
		}
		return nil, fmt.Errorf("relay: %s", resp.Status)
	}
	return &or, nil
}

// waitOpen blocks until both channels reported open, the connection
// failed, or the deadline passed.
func (n *netConn) waitOpen(opened chan string) error {
	pending := map[string]bool{"ctrl": true, "game": true}
	deadline := time.After(connectTimeout)
	for len(pending) > 0 {
		select {
		case label := <-opened:
			delete(pending, label)
		case reason := <-n.closed:
			return errors.New(reason)
		case <-deadline:
			n.close()
			return errors.New("timed out establishing connection")
		}
	}
	return nil
}

// connect performs the signaling handshake with the relay and returns a
// connection with both data channels open, the assigned role ("host" or
// "guest"), and the room code. With quick set, the relay pairs us with a
// waiting opponent and room is ignored.
func connect(room string, create, quick bool) (*netConn, string, string, error) {
	pc, err := webrtc.NewPeerConnection(iceConfiguration())
	if err != nil {
		return nil, "", "", err
	}

	// Control: reliable and ordered (Pion defaults).
	ctrl, err := pc.CreateDataChannel("ctrl", nil)
	if err != nil {
		_ = pc.Close()
		return nil, "", "", err
	}
	// Game state: unreliable and unordered, like UDP.
	unordered := false
	noRetransmits := uint16(0)
	game, err := pc.CreateDataChannel("game", &webrtc.DataChannelInit{
		Ordered:        &unordered,
		MaxRetransmits: &noRetransmits,
	})
	if err != nil {
		_ = pc.Close()
		return nil, "", "", err
	}

	n := &netConn{pc: pc, ctrl: ctrl, game: game, closed: make(chan string, 1)}

	ctrl.OnMessage(func(m webrtc.DataChannelMessage) { n.enqueue("ctrl", string(m.Data)) })
	game.OnMessage(func(m webrtc.DataChannelMessage) { n.enqueue("game", string(m.Data)) })

	opened := make(chan string, 2)
	ctrl.OnOpen(func() { opened <- "ctrl" })
	game.OnOpen(func() { opened <- "game" })

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		// Run in a goroutine: shutdown closes the connection, which
		// must not run inside the callback.
		switch state {
		case webrtc.PeerConnectionStateDisconnected:
			go n.shutdown("connection lost")
		case webrtc.PeerConnectionStateFailed:
			go n.shutdown("connection failed")
		case webrtc.PeerConnectionStateClosed:
			go n.shutdown("connection closed")
		}
	})

	// Non-trickle ICE: gather all candidates before sending the offer.
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		n.close()
		return nil, "", "", err
	}
	if err = pc.SetLocalDescription(offer); err != nil {
		n.close()
		return nil, "", "", err
	}
	select {
	case <-webrtc.GatheringCompletePromise(pc):
	case <-time.After(gatherTimeout):
	}

	or, err := signalPost(pc.LocalDescription().SDP, room, create, quick)
	if err != nil {
		n.close()
		return nil, "", "", err
	}

	err = pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  or.SDP,
	})
	if err != nil {
		n.close()
		return nil, "", "", err
	}

	if err := n.waitOpen(opened); err != nil {
		return nil, "", "", err
	}
	return n, or.Role, or.Room, nil
}

// enqueue appends an incoming message to the queue of its channel.
func (n *netConn) enqueue(label, msg string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if label == "ctrl" {
		n.ctrlIn = append(n.ctrlIn, msg)
	} else {
		n.gameIn = append(n.gameIn, msg)
	}
}
