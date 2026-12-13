package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/henzmiguel/games/games/internal/signaling"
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
func signal(t *testing.T, url, roomCode string, create, quick bool, pc *webrtc.PeerConnection) (int, signaling.OfferResponse) {
	t.Helper()

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("CreateOffer: %v", err)
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatalf("SetLocalDescription: %v", err)
	}
	<-webrtc.GatheringCompletePromise(pc)

	body, _ := json.Marshal(signaling.OfferRequest{
		SDP:    pc.LocalDescription().SDP,
		Room:   roomCode,
		Create: create,
		Quick:  quick,
	})
	resp, err := http.Post(url+"/api/offer", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /api/offer: %v", err)
	}
	defer resp.Body.Close()

	var or signaling.OfferResponse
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
func dial(t *testing.T, url, roomCode string, create, quick bool) (*testClient, signaling.OfferResponse) {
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

	status, or := signal(t, url, roomCode, create, quick, c.pc)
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
	host, hostResp := dial(t, ts.URL, "", true, false)
	if hostResp.Role != "host" {
		t.Fatalf("role = %q, want host", hostResp.Role)
	}
	if len(hostResp.Room) != roomCodeLength {
		t.Fatalf("room code = %q, want %d chars", hostResp.Room, roomCodeLength)
	}

	// 2. Guest joins with the code.
	guest, guestResp := dial(t, ts.URL, hostResp.Room, false, false)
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
	status, or := signal(t, ts.URL, hostResp.Room, false, false, pc3)
	if status != http.StatusConflict {
		t.Fatalf("third join status = %d (%q), want 409", status, or.Error)
	}
}

func TestQuickMatchPairsClients(t *testing.T) {
	ts := httptest.NewServer(newRelayServer().handler())
	defer ts.Close()

	// 1. First quickmatch client waits for an opponent as host.
	first, firstResp := dial(t, ts.URL, "", false, true)
	if firstResp.Role != "host" {
		t.Fatalf("first role = %q, want host", firstResp.Role)
	}

	// 2. Second quickmatch client is paired into the same room as guest.
	second, secondResp := dial(t, ts.URL, "", false, true)
	if secondResp.Role != "guest" {
		t.Fatalf("second role = %q, want guest", secondResp.Role)
	}
	if secondResp.Room != firstResp.Room {
		t.Fatalf("rooms differ: %q vs %q", firstResp.Room, secondResp.Room)
	}

	// 3. The host is notified on the ctrl channel, as with a code join.
	if m := waitMsg(t, first.ctrlIn, "peer_joined"); m != `{"type":"peer_joined"}` {
		t.Fatalf("unexpected host message: %s", m)
	}

	// 4. Messages flow between the paired clients.
	if err := second.game.SendText(`{"type":"input","y":7}`); err != nil {
		t.Fatalf("second send: %v", err)
	}
	if m := waitMsg(t, first.gameIn, "relayed input"); m != `{"type":"input","y":7}` {
		t.Fatalf("first got %q", m)
	}

	// 5. Quickmatch rooms are not addressable: joining by code fails, and
	// the full room is skipped by a third quickmatch client, which waits
	// for its own opponent instead.
	pc := newTestPC(t)
	if _, err := pc.CreateDataChannel("ctrl", nil); err != nil {
		t.Fatalf("CreateDataChannel: %v", err)
	}
	status, or := signal(t, ts.URL, firstResp.Room, false, false, pc)
	if status != http.StatusNotFound {
		t.Fatalf("join quick room by code = %d (%q), want 404", status, or.Error)
	}

	_, thirdResp := dial(t, ts.URL, "", false, true)
	if thirdResp.Role != "host" {
		t.Fatalf("third role = %q, want host", thirdResp.Role)
	}
	if thirdResp.Room == firstResp.Room {
		t.Fatalf("third client reused full room %q", thirdResp.Room)
	}
}

// TestGathersPublicCandidate verifies that this host can reach a STUN server
// and therefore advertise a public (srflx) candidate, which is what lets a
// player outside the relay's LAN hole-punch in. Depends on outbound network
// access, so it is opt-in.
func TestGathersPublicCandidate(t *testing.T) {
	if os.Getenv("PONG_TEST_STUN") == "" {
		t.Skip("set PONG_TEST_STUN=1 to check outbound STUN reachability")
	}

	pc, err := newRelayServer().api.NewPeerConnection(signaling.ICEConfiguration())
	if err != nil {
		t.Fatalf("NewPeerConnection: %v", err)
	}
	defer pc.Close()

	// ICE only gathers for negotiated media/data lines, so this mirrors the
	// real offer, which always carries the two data channels.
	if _, err := pc.CreateDataChannel("ctrl", nil); err != nil {
		t.Fatalf("CreateDataChannel: %v", err)
	}

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("CreateOffer: %v", err)
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatalf("SetLocalDescription: %v", err)
	}
	select {
	case <-webrtc.GatheringCompletePromise(pc):
	case <-time.After(20 * time.Second):
		t.Fatal("gathering timed out")
	}

	sdp := pc.LocalDescription().SDP
	var reflexive []string
	for _, line := range strings.Split(sdp, "\n") {
		if strings.Contains(line, " typ srflx") {
			reflexive = append(reflexive, strings.TrimSpace(line))
		}
	}
	if len(reflexive) == 0 {
		t.Fatalf("no reflexive candidate; STUN unreachable from this host:\n%s", sdp)
	}
	t.Logf("public candidate: %s", strings.Join(reflexive, " | "))
}

func TestJoinMissingRoom(t *testing.T) {
	ts := httptest.NewServer(newRelayServer().handler())
	defer ts.Close()

	pc := newTestPC(t)
	if _, err := pc.CreateDataChannel("ctrl", nil); err != nil {
		t.Fatalf("CreateDataChannel: %v", err)
	}
	status, or := signal(t, ts.URL, "ZZZZ", false, false, pc)
	if status != http.StatusNotFound {
		t.Fatalf("status = %d (%q), want 404", status, or.Error)
	}
}

func TestPeerLeftNotification(t *testing.T) {
	ts := httptest.NewServer(newRelayServer().handler())
	defer ts.Close()

	host, hostResp := dial(t, ts.URL, "", true, false)

	guest, _ := dial(t, ts.URL, hostResp.Room, false, false)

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
	status, or := signal(t, ts.URL, hostResp.Room, false, false, pc)
	if status != http.StatusNotFound {
		t.Fatalf("status after teardown = %d (%q), want 404", status, or.Error)
	}
}
