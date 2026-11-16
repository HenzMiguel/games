//go:build js

package main

// Browser transport: the browser's native RTCPeerConnection. Pion cannot
// be used here — Go's net package is a fake on js/wasm, so Pion's ICE
// would have no real UDP sockets. The browser's own stack has real
// network access and interoperates with the Pion relay directly (this is
// why the server enables mDNS resolution: browsers offer .local
// candidates).

import (
	"errors"
	"fmt"
	"syscall/js"
	"time"
)

type jsTransport struct {
	pc   js.Value
	ctrl js.Value
	game js.Value
}

func (t *jsTransport) sendCtrl(s string) error { return jsSend(t.ctrl, s) }
func (t *jsTransport) sendGame(s string) error { return jsSend(t.game, s) }
func (t *jsTransport) close() error            { t.pc.Call("close"); return nil }

// jsSend sends on a browser data channel, converting JS exceptions into
// Go errors instead of panics.
func jsSend(dc js.Value, s string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("datachannel send: %v", r)
		}
	}()
	if dc.Get("readyState").String() != "open" {
		return errors.New("datachannel not open")
	}
	dc.Call("send", s)
	return nil
}

// awaitPromise resolves a JS promise. The callbacks leak deliberately:
// connects are rare and releasing them mid-flight is riskier.
func awaitPromise(p js.Value) (js.Value, error) {
	ok := make(chan js.Value, 1)
	fail := make(chan string, 1)
	p.Call("then", js.FuncOf(func(this js.Value, args []js.Value) any {
		ok <- args[0]
		return nil
	})).Call("catch", js.FuncOf(func(this js.Value, args []js.Value) any {
		fail <- js.Global().Get("String").Invoke(args[0]).String()
		return nil
	}))
	select {
	case v := <-ok:
		return v, nil
	case e := <-fail:
		return js.Value{}, errors.New(e)
	case <-time.After(connectTimeout):
		return js.Value{}, errors.New("operation timed out")
	}
}

// connect performs the signaling handshake with the relay and returns a
// connection with both data channels open, the assigned role ("host" or
// "guest"), and the room code.
func connect(room string, create bool) (*netConn, string, string, error) {
	rtc := js.Global().Get("RTCPeerConnection")
	if rtc.IsUndefined() {
		return nil, "", "", errors.New("RTCPeerConnection not available")
	}
	pc := rtc.New()

	// Control: reliable and ordered (browser defaults).
	ctrl := pc.Call("createDataChannel", "ctrl")
	// Game state: unreliable and unordered, like UDP.
	gameOpts := js.Global().Get("Object").New()
	gameOpts.Set("ordered", false)
	gameOpts.Set("maxRetransmits", 0)
	game := pc.Call("createDataChannel", "game", gameOpts)

	t := &jsTransport{pc: pc, ctrl: ctrl, game: game}
	n := newNetConn(t)

	opened := make(chan string, 2)
	wire := func(label string, dc js.Value) {
		dc.Set("onopen", js.FuncOf(func(this js.Value, args []js.Value) any {
			select {
			case opened <- label:
			default:
			}
			return nil
		}))
		dc.Set("onmessage", js.FuncOf(func(this js.Value, args []js.Value) any {
			n.enqueue(label, args[0].Get("data").String())
			return nil
		}))
	}
	wire("ctrl", ctrl)
	wire("game", game)

	pc.Set("onconnectionstatechange", js.FuncOf(func(this js.Value, args []js.Value) any {
		switch pc.Get("connectionState").String() {
		case "disconnected":
			go n.shutdown("connection lost")
		case "failed":
			go n.shutdown("connection failed")
		case "closed":
			go n.shutdown("connection closed")
		}
		return nil
	}))

	// Non-trickle ICE: gather all candidates before POSTing the offer.
	offer, err := awaitPromise(pc.Call("createOffer"))
	if err != nil {
		n.close()
		return nil, "", "", err
	}
	if _, err = awaitPromise(pc.Call("setLocalDescription", offer)); err != nil {
		n.close()
		return nil, "", "", err
	}
	if pc.Get("iceGatheringState").String() != "complete" {
		done := make(chan struct{})
		var cb js.Func
		cb = js.FuncOf(func(this js.Value, args []js.Value) any {
			if pc.Get("iceGatheringState").String() == "complete" {
				cb.Release()
				close(done)
			}
			return nil
		})
		pc.Set("onicegatheringstatechange", cb)
		select {
		case <-done:
		case <-time.After(gatherTimeout):
		}
	}

	or, err := signalPost(pc.Get("localDescription").Get("sdp").String(), room, create)
	if err != nil {
		n.close()
		return nil, "", "", err
	}

	answer := js.Global().Get("Object").New()
	answer.Set("type", "answer")
	answer.Set("sdp", or.SDP)
	if _, err = awaitPromise(pc.Call("setRemoteDescription", answer)); err != nil {
		n.close()
		return nil, "", "", err
	}

	if err := n.waitOpen(opened); err != nil {
		return nil, "", "", err
	}
	return n, or.Role, or.Room, nil
}
