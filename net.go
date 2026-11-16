package main

// Client side of the relayed WebRTC connection. The relay server
// (see server/) terminates one peer connection per client and forwards
// messages between the two peers in a room, preserving channel labels,
// so "ctrl" stays reliable/ordered and "game" stays
// unreliable/unordered end to end.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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

// Mirrored from the relay server (server/main.go).
type offerRequest struct {
	SDP    string `json:"sdp"`
	Room   string `json:"room"`
	Create bool   `json:"create"`
}

type offerResponse struct {
	SDP   string `json:"sdp,omitempty"`
	Role  string `json:"role,omitempty"`
	Room  string `json:"room,omitempty"`
	Error string `json:"error,omitempty"`
}

// netConn owns the peer connection and both data channels. Incoming
// messages are queued and drained once per frame by the game loop, so
// all game state stays on the main goroutine.
type netConn struct {
	pc   *webrtc.PeerConnection
	ctrl *webrtc.DataChannel
	game *webrtc.DataChannel

	mu     sync.Mutex
	ctrlIn []string
	gameIn []string

	closed chan string
	once   sync.Once
}

// shutdown tears down the connection exactly once. A non-empty reason is
// delivered on the closed channel for the game loop to pick up; the
// channel is buffered, so this never blocks a Pion callback goroutine.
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

// connect performs the signaling handshake with the relay and returns a
// connection with both data channels open, the assigned role ("host" or
// "guest"), and the room code.
func connect(room string, create bool) (*netConn, string, string, error) {
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, "", "", err
	}

	n := &netConn{pc: pc, closed: make(chan string, 1)}

	// Control: reliable and ordered (Pion defaults).
	if n.ctrl, err = pc.CreateDataChannel("ctrl", nil); err != nil {
		_ = pc.Close()
		return nil, "", "", err
	}
	// Game state: unreliable and unordered, like UDP.
	unordered := false
	noRetransmits := uint16(0)
	if n.game, err = pc.CreateDataChannel("game", &webrtc.DataChannelInit{
		Ordered:        &unordered,
		MaxRetransmits: &noRetransmits,
	}); err != nil {
		_ = pc.Close()
		return nil, "", "", err
	}

	n.ctrl.OnMessage(func(m webrtc.DataChannelMessage) {
		n.mu.Lock()
		n.ctrlIn = append(n.ctrlIn, string(m.Data))
		n.mu.Unlock()
	})
	n.game.OnMessage(func(m webrtc.DataChannelMessage) {
		n.mu.Lock()
		n.gameIn = append(n.gameIn, string(m.Data))
		n.mu.Unlock()
	})

	opened := make(chan string, 2)
	n.ctrl.OnOpen(func() { opened <- "ctrl" })
	n.game.OnOpen(func() { opened <- "game" })

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		// Run in a goroutine: shutdown calls pc.Close, which must not
		// run inside Pion's callback.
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
		_ = pc.Close()
		return nil, "", "", err
	}
	if err = pc.SetLocalDescription(offer); err != nil {
		_ = pc.Close()
		return nil, "", "", err
	}
	select {
	case <-webrtc.GatheringCompletePromise(pc):
	case <-time.After(gatherTimeout):
	}

	body, _ := json.Marshal(offerRequest{
		SDP:    pc.LocalDescription().SDP,
		Room:   room,
		Create: create,
	})
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Post(offerURL(), "application/json", bytes.NewReader(body))
	if err != nil {
		_ = pc.Close()
		return nil, "", "", fmt.Errorf("relay unreachable: %w", err)
	}
	defer resp.Body.Close()

	var or offerResponse
	if err := json.NewDecoder(resp.Body).Decode(&or); err != nil {
		_ = pc.Close()
		return nil, "", "", fmt.Errorf("bad relay response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = pc.Close()
		if or.Error != "" {
			return nil, "", "", errors.New(or.Error)
		}
		return nil, "", "", fmt.Errorf("relay: %s", resp.Status)
	}

	err = pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  or.SDP,
	})
	if err != nil {
		_ = pc.Close()
		return nil, "", "", err
	}

	// Wait until both channels are usable before handing the connection
	// to the game loop.
	pending := map[string]bool{"ctrl": true, "game": true}
	deadline := time.After(connectTimeout)
	for len(pending) > 0 {
		select {
		case label := <-opened:
			delete(pending, label)
		case reason := <-n.closed:
			return nil, "", "", errors.New(reason)
		case <-deadline:
			n.close()
			return nil, "", "", errors.New("timed out establishing connection")
		}
	}

	return n, or.Role, or.Room, nil
}
