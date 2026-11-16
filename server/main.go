// Command server serves the WebAssembly build of Pong and acts as a WebRTC
// relay: each browser client opens a Pion data channel to the server, and the
// server pairs two clients in a room and forwards messages between them.
//
// Run from the repository root: go run ./server
package main

import (
	"crypto/rand"
	"encoding/json"
	"log"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

const (
	maxPeersPerRoom = 2
	roomCodeLength  = 4
	// alphabet without ambiguous characters (no 0/O, 1/I)
	roomAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

type peer struct {
	pc   *webrtc.PeerConnection
	dcs  map[string]*webrtc.DataChannel // by label: "ctrl", "game"
	role string                         // "host" or "guest"
}

// channel returns the peer's data channel with the given label.
func (p *peer) channel(label string) *webrtc.DataChannel {
	return p.dcs[label]
}

type room struct {
	code  string
	peers []*peer
}

type relayServer struct {
	api   *webrtc.API
	mu    sync.Mutex
	rooms map[string]*room
}

func newRelayServer() *relayServer {
	// Browsers offer mDNS (.local) host candidates; let Pion resolve them.
	se := webrtc.SettingEngine{}
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeQueryOnly)

	return &relayServer{
		api:   webrtc.NewAPI(webrtc.WithSettingEngine(se)),
		rooms: make(map[string]*room),
	}
}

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

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *relayServer) handleOffer(w http.ResponseWriter, r *http.Request) {
	var req offerRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, offerResponse{Error: "invalid request body"})
		return
	}
	if req.SDP == "" {
		writeJSON(w, http.StatusBadRequest, offerResponse{Error: "missing sdp"})
		return
	}

	s.mu.Lock()
	var rm *room
	role := "host"
	if req.Create {
		rm = &room{code: s.newRoomCodeLocked()}
		s.rooms[rm.code] = rm
	} else {
		role = "guest"
		code := strings.ToUpper(strings.TrimSpace(req.Room))
		rm = s.rooms[code]
		if rm == nil {
			s.mu.Unlock()
			writeJSON(w, http.StatusNotFound, offerResponse{Error: "room not found"})
			return
		}
		if len(rm.peers) >= maxPeersPerRoom {
			s.mu.Unlock()
			writeJSON(w, http.StatusConflict, offerResponse{Error: "room is full"})
			return
		}
	}
	p := &peer{role: role, dcs: make(map[string]*webrtc.DataChannel)}
	rm.peers = append(rm.peers, p)
	s.mu.Unlock()

	pc, err := s.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		s.teardown(rm, p)
		writeJSON(w, http.StatusInternalServerError, offerResponse{Error: err.Error()})
		return
	}
	p.pc = pc

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		label := dc.Label()
		s.mu.Lock()
		p.dcs[label] = dc
		s.mu.Unlock()

		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			s.relay(rm, p, label, msg)
		})
		if label == "ctrl" {
			dc.OnOpen(func() {
				s.notifyPeerJoined(rm, p)
			})
		}
	})

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateDisconnected,
			webrtc.PeerConnectionStateFailed,
			webrtc.PeerConnectionStateClosed:
			s.teardown(rm, p)
		}
	})

	err = pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  req.SDP,
	})
	if err != nil {
		s.teardown(rm, p)
		writeJSON(w, http.StatusBadRequest, offerResponse{Error: "bad offer: " + err.Error()})
		return
	}

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		s.teardown(rm, p)
		writeJSON(w, http.StatusInternalServerError, offerResponse{Error: err.Error()})
		return
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		s.teardown(rm, p)
		writeJSON(w, http.StatusInternalServerError, offerResponse{Error: err.Error()})
		return
	}

	// Clean up peers that never establish a connection.
	time.AfterFunc(time.Minute, func() {
		if pc.ConnectionState() != webrtc.PeerConnectionStateConnected {
			s.teardown(rm, p)
		}
	})

	// Non-trickle ICE: include all candidates in the answer.
	select {
	case <-webrtc.GatheringCompletePromise(pc):
	case <-time.After(10 * time.Second):
	}

	log.Printf("room %s: %s connected (%d/%d peers)", rm.code, role, len(rm.peers), maxPeersPerRoom)
	writeJSON(w, http.StatusOK, offerResponse{
		SDP:  pc.LocalDescription().SDP,
		Role: role,
		Room: rm.code,
	})
}

// relay forwards a message from one peer to the other peer's channel
// with the same label, so "ctrl" stays reliable and "game" stays
// unreliable/unordered end to end.
func (s *relayServer) relay(rm *room, from *peer, label string, msg webrtc.DataChannelMessage) {
	s.mu.Lock()
	var to *peer
	for _, p := range rm.peers {
		if p != from {
			to = p
		}
	}
	s.mu.Unlock()

	if to == nil {
		return
	}
	dc := to.channel(label)
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	if msg.IsString {
		_ = dc.SendText(string(msg.Data))
	} else {
		_ = dc.Send(msg.Data)
	}
}

// notifyPeerJoined tells the host that an opponent is ready to play.
func (s *relayServer) notifyPeerJoined(rm *room, joined *peer) {
	if joined.role != "guest" {
		return
	}
	s.mu.Lock()
	var other *peer
	for _, p := range rm.peers {
		if p != joined {
			other = p
		}
	}
	s.mu.Unlock()

	if other == nil {
		return
	}
	if dc := other.channel("ctrl"); dc != nil && dc.ReadyState() == webrtc.DataChannelStateOpen {
		_ = dc.SendText(`{"type":"peer_joined"}`)
	}
}

// teardown removes the room and closes both peers, notifying the survivor.
func (s *relayServer) teardown(rm *room, gone *peer) {
	s.mu.Lock()
	if s.rooms[rm.code] != rm {
		s.mu.Unlock() // already torn down
		return
	}
	var survivors []*peer
	for _, p := range rm.peers {
		if p != gone {
			survivors = append(survivors, p)
		}
	}
	delete(s.rooms, rm.code)
	s.mu.Unlock()

	log.Printf("room %s: %s left, tearing down", rm.code, gone.role)

	if gone.pc != nil {
		_ = gone.pc.Close()
	}
	for _, other := range survivors {
		if dc := other.channel("ctrl"); dc != nil && dc.ReadyState() == webrtc.DataChannelStateOpen {
			_ = dc.SendText(`{"type":"peer_left"}`)
			// Graceful: closing the channel flushes the queued message
			// first, unlike closing the whole peer connection.
			_ = dc.Close()
		}
		// Make sure the survivor does not linger even if its client
		// never reacts to peer_left.
		if other.pc != nil {
			time.AfterFunc(2*time.Second, func() { other.pc.Close() })
		}
	}
}

// newRoomCodeLocked generates a unique room code. Caller must hold s.mu.
func (s *relayServer) newRoomCodeLocked() string {
	for {
		b := make([]byte, roomCodeLength)
		if _, err := rand.Read(b); err != nil {
			panic(err)
		}
		code := make([]byte, roomCodeLength)
		for i := range b {
			code[i] = roomAlphabet[int(b[i])%len(roomAlphabet)]
		}
		if s.rooms[string(code)] == nil {
			return string(code)
		}
	}
}

func (s *relayServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/offer", s.handleOffer)
	mux.Handle("/", http.FileServer(http.Dir("web")))
	return mux
}

func main() {
	// Make sure .wasm files are served with the correct MIME type,
	// required for WebAssembly.instantiateStreaming.
	if err := mime.AddExtensionType(".wasm", "application/wasm"); err != nil {
		log.Fatal(err)
	}

	addr := ":8080"
	log.Printf("Serving Pong at http://localhost%s", addr)
	for _, ip := range lanIPv4s() {
		log.Printf("On your local network: http://%s%s", ip, addr)
	}
	log.Fatal(http.ListenAndServe(addr, newRelayServer().handler()))
}

// lanIPv4s returns the machine's non-loopback IPv4 addresses.
func lanIPv4s() []string {
	var out []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		// Skip virtual/container bridges.
		name := iface.Name
		if strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "br-") ||
			strings.HasPrefix(name, "veth") || strings.HasPrefix(name, "virbr") {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
				out = append(out, ipnet.IP.String())
			}
		}
	}
	return out
}
