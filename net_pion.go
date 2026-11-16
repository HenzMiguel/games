//go:build !js

package main

// Native transport: a Pion peer connection with two data channels.

import (
	"time"

	"github.com/pion/webrtc/v4"
)

type pionTransport struct {
	pc   *webrtc.PeerConnection
	ctrl *webrtc.DataChannel
	game *webrtc.DataChannel
}

func (t *pionTransport) sendCtrl(s string) error { return t.ctrl.SendText(s) }
func (t *pionTransport) sendGame(s string) error { return t.game.SendText(s) }
func (t *pionTransport) close() error            { return t.pc.Close() }

// connect performs the signaling handshake with the relay and returns a
// connection with both data channels open, the assigned role ("host" or
// "guest"), and the room code.
func connect(room string, create bool) (*netConn, string, string, error) {
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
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

	t := &pionTransport{pc: pc, ctrl: ctrl, game: game}
	n := newNetConn(t)

	ctrl.OnMessage(func(m webrtc.DataChannelMessage) { n.enqueue("ctrl", string(m.Data)) })
	game.OnMessage(func(m webrtc.DataChannelMessage) { n.enqueue("game", string(m.Data)) })

	opened := make(chan string, 2)
	ctrl.OnOpen(func() { opened <- "ctrl" })
	game.OnOpen(func() { opened <- "game" })

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		// Run in a goroutine: shutdown closes the connection, which
		// must not run inside Pion's callback.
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

	or, err := signalPost(pc.LocalDescription().SDP, room, create)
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
