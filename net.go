package main

// Client side of the relayed WebRTC connection. The relay server
// (see server/) terminates one peer connection per client and forwards
// messages between the two peers in a room, preserving channel labels,
// so "ctrl" stays reliable/ordered and "game" stays
// unreliable/unordered end to end.
//
// Every hop is a WebRTC data channel: native builds use Pion
// (net_pion.go), browser builds use the browser's RTCPeerConnection via
// syscall/js (net_js.go). This file holds the platform-independent
// parts: the message queues, the signaling POST, and the open wait.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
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

// transport is the platform-specific WebRTC endpoint.
type transport interface {
	sendCtrl(s string) error
	sendGame(s string) error
	close() error
}

// netConn owns the connection and both data channels. Incoming messages
// are queued and drained once per frame by the game loop, so all game
// state stays on the main goroutine.
type netConn struct {
	transport

	closed chan string
	once   sync.Once

	mu     sync.Mutex
	ctrlIn []string
	gameIn []string
}

func newNetConn(t transport) *netConn {
	return &netConn{transport: t, closed: make(chan string, 1)}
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

// shutdown tears down the connection exactly once. A non-empty reason is
// delivered on the closed channel for the game loop to pick up; the
// channel is buffered, so this never blocks a callback goroutine.
func (n *netConn) shutdown(reason string) {
	n.once.Do(func() {
		if reason != "" {
			n.closed <- reason
		}
		_ = n.transport.close()
	})
}

// close terminates the connection deliberately, without notifying anyone.
func (n *netConn) close() { n.shutdown("") }

// send queues a control message; false means it could not be queued.
func (n *netConn) send(s string) bool {
	return n.transport.sendCtrl(s) == nil
}

// sendGame queues a state/input message on the lossy channel. Dropped
// packets are fine by design: the next frame carries fresh data.
func (n *netConn) sendGame(s string) {
	_ = n.transport.sendGame(s)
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
func signalPost(sdp, room string, create bool) (*offerResponse, error) {
	body, _ := json.Marshal(offerRequest{SDP: sdp, Room: room, Create: create})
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
