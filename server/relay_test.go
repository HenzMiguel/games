package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

// testClient mirrors the real game client: a reliable "ctrl" channel and an
// unreliable/unordered "game" channel.
type testClient struct {
	pc     *webrtc.PeerConnection
	ctrl   *webrtc.DataChannel
	game   *webrtc.DataChannel
	ctrlIn chan string
	gameIn chan string
}

func collect(dc *webrtc.DataChannel, ch chan string) {
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		ch <- string(msg.Data)
	})
}

// signal performs the HTTP part of the handshake and returns the response.
func signal(t *testing.T, url, roomCode string, create bool, pc *webrtc.PeerConnection) (int, offerResponse) {
	t.Helper()

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("CreateOffer: %v", err)
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatalf("SetLocalDescription: %v", err)
	}
	<-webrtc.GatheringCompletePromise(pc)

	body, _ := json.Marshal(offerRequest{
		SDP:    pc.LocalDescription().SDP,
		Room:   roomCode,
		Create: create,
	})
	resp, err := http.Post(url+"/api/offer", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /api/offer: %v", err)
	}
	defer resp.Body.Close()

	var or offerResponse
	if err := json.NewDecoder(resp.Body).Decode(&or); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.StatusCode == http.StatusOK {
		err = pc.SetRemoteDescription(webrtc.SessionDescription{
			Type: webrtc.SDPTypeAnswer,
			SDP:  or.SDP,
		})
		if err != nil {
			t.Fatalf("SetRemoteDescription: %v", err)
		}
	}
	return resp.StatusCode, or
}

func newTestPC(t *testing.T) *webrtc.PeerConnection {
	t.Helper()
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { pc.Close() })
	return pc
}

// dial creates a two-channel client connected to the relay at url.
func dial(t *testing.T, url, roomCode string, create bool) (*testClient, offerResponse) {
	t.Helper()

	c := &testClient{
		pc:     newTestPC(t),
		ctrlIn: make(chan string, 16),
		gameIn: make(chan string, 16),
	}

	open := make(chan string, 2)
	onOpen := func(label string) func() {
		return func() { open <- label }
	}

	var err error
	c.ctrl, err = c.pc.CreateDataChannel("ctrl", nil)
	if err != nil {
		t.Fatalf("CreateDataChannel ctrl: %v", err)
	}
	c.ctrl.OnOpen(onOpen("ctrl"))
	collect(c.ctrl, c.ctrlIn)

	unordered := false
	noRetransmits := uint16(0)
	c.game, err = c.pc.CreateDataChannel("game", &webrtc.DataChannelInit{
		Ordered:        &unordered,
		MaxRetransmits: &noRetransmits,
	})
	if err != nil {
		t.Fatalf("CreateDataChannel game: %v", err)
	}
	c.game.OnOpen(onOpen("game"))
	collect(c.game, c.gameIn)

	status, or := signal(t, url, roomCode, create, c.pc)
	if status != http.StatusOK {
		t.Fatalf("signal status = %d, error = %q", status, or.Error)
	}

	opened := map[string]bool{}
	timeout := time.After(10 * time.Second)
	for !opened["ctrl"] || !opened["game"] {
		select {
		case label := <-open:
			opened[label] = true
		case <-timeout:
			t.Fatal("data channels did not open")
		}
	}
	return c, or
}

func waitMsg(t *testing.T, ch chan string, what string) string {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		return ""
	}
}

func TestRelayEndToEnd(t *testing.T) {
	ts := httptest.NewServer(newRelayServer().handler())
	defer ts.Close()

	// 1. Host creates a room.
	host, hostResp := dial(t, ts.URL, "", true)
	if hostResp.Role != "host" {
		t.Fatalf("role = %q, want host", hostResp.Role)
	}
	if len(hostResp.Room) != roomCodeLength {
		t.Fatalf("room code = %q, want %d chars", hostResp.Room, roomCodeLength)
	}

	// 2. Guest joins with the code.
	guest, guestResp := dial(t, ts.URL, hostResp.Room, false)
	if guestResp.Role != "guest" {
		t.Fatalf("role = %q, want guest", guestResp.Role)
	}

	// 3. Host is notified about the guest on the ctrl channel.
	if m := waitMsg(t, host.ctrlIn, "peer_joined"); m != `{"type":"peer_joined"}` {
		t.Fatalf("unexpected host message: %s", m)
	}

	// 4. Relay guest -> host on the game channel.
	if err := guest.game.SendText(`{"type":"input","y":512}`); err != nil {
		t.Fatalf("guest send: %v", err)
	}
	if m := waitMsg(t, host.gameIn, "relayed input"); m != `{"type":"input","y":512}` {
		t.Fatalf("host got %q", m)
	}

	// 5. Relay host -> guest on the game channel.
	if err := host.game.SendText(`{"type":"state","bx":512}`); err != nil {
		t.Fatalf("host send: %v", err)
	}
	if m := waitMsg(t, guest.gameIn, "relayed state"); m != `{"type":"state","bx":512}` {
		t.Fatalf("guest got %q", m)
	}

	// 6. Relay host -> guest on the ctrl channel.
	if err := host.ctrl.SendText(`{"type":"start"}`); err != nil {
		t.Fatalf("host ctrl send: %v", err)
	}
	if m := waitMsg(t, guest.ctrlIn, "relayed ctrl"); m != `{"type":"start"}` {
		t.Fatalf("guest got %q", m)
	}

	// 7. A third client cannot join a full room.
	pc3 := newTestPC(t)
	if _, err := pc3.CreateDataChannel("ctrl", nil); err != nil {
		t.Fatalf("CreateDataChannel 3: %v", err)
	}
	status, or := signal(t, ts.URL, hostResp.Room, false, pc3)
	if status != http.StatusConflict {
		t.Fatalf("third join status = %d (%q), want 409", status, or.Error)
	}
}

func TestJoinMissingRoom(t *testing.T) {
	ts := httptest.NewServer(newRelayServer().handler())
	defer ts.Close()

	pc := newTestPC(t)
	if _, err := pc.CreateDataChannel("ctrl", nil); err != nil {
		t.Fatalf("CreateDataChannel: %v", err)
	}
	status, or := signal(t, ts.URL, "ZZZZ", false, pc)
	if status != http.StatusNotFound {
		t.Fatalf("status = %d (%q), want 404", status, or.Error)
	}
}

func TestPeerLeftNotification(t *testing.T) {
	ts := httptest.NewServer(newRelayServer().handler())
	defer ts.Close()

	host, hostResp := dial(t, ts.URL, "", true)

	guest, _ := dial(t, ts.URL, hostResp.Room, false)

	if m := waitMsg(t, host.ctrlIn, "peer_joined"); m != `{"type":"peer_joined"}` {
		t.Fatalf("unexpected host message: %s", m)
	}

	// Guest disconnects abruptly (whole peer connection).
	if err := guest.pc.Close(); err != nil {
		t.Fatalf("guest close: %v", err)
	}

	if m := waitMsg(t, host.ctrlIn, "peer_left"); m != `{"type":"peer_left"}` {
		t.Fatalf("host got %q, want peer_left", m)
	}

	// The room must be deleted: joining it now fails with 404.
	pc := newTestPC(t)
	if _, err := pc.CreateDataChannel("ctrl", nil); err != nil {
		t.Fatalf("CreateDataChannel: %v", err)
	}
	status, or := signal(t, ts.URL, hostResp.Room, false, pc)
	if status != http.StatusNotFound {
		t.Fatalf("status after teardown = %d (%q), want 404", status, or.Error)
	}
}
