// Command server serves the WebAssembly build of Pong and acts as a WebRTC
// relay: each browser client opens a Pion data channel to the server, and the
// server pairs two clients in a room and forwards messages between them.
//
// Run from the repository root, which is where the static client lives:
//
//	go run ./cmd/server
package main

import (
	"crypto/rand"
	"encoding/json"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/henzmiguel/games/games/internal/signaling"
	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

const (
	maxPeersPerRoom = 2
	trainingRoomKey = "training"
	roomCodeLength  = 4
	// alphabet without ambiguous characters (no 0/O, 1/I)
	roomAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

	// Each peer connection binds one UDP port for ICE/DTLS/SCTP. Random
	// ephemeral ports cannot be allowlisted in a host firewall, so the
	// relay uses a fixed range. Keep it in sync with the ufw rule in the
	// deployment (see DEPLOY.md).
	iceUDPPortMin = 40000
	iceUDPPortMax = 40499
)

type peer struct {
	pc               *webrtc.PeerConnection
	dcs              map[string]*webrtc.DataChannel // by label: "ctrl", "game"
	role             string                         // "host" or "guest"
	waitingForPlayer bool                           // the training bot has requested a match
}

// channel returns the peer's data channel with the given label.
func (p *peer) channel(label string) *webrtc.DataChannel {
	return p.dcs[label]
}

type room struct {
	code  string
	peers []*peer
	// quick marks rooms created by quickmatch: they are not addressable
	// by code, they only exist to pair two clients that both asked for
	// an opponent.
	quick    bool
	training bool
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
	// Deterministic UDP ports: see iceUDPPortMin/iceUDPPortMax.
	se.SetEphemeralUDPPortRange(iceUDPPortMin, iceUDPPortMax)

	return &relayServer{
		api:   webrtc.NewAPI(webrtc.WithSettingEngine(se)),
		rooms: make(map[string]*room),
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *relayServer) handleOffer(w http.ResponseWriter, r *http.Request) {
	var req signaling.OfferRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, signaling.OfferResponse{Error: "invalid request body"})
		return
	}
	if req.SDP == "" {
		writeJSON(w, http.StatusBadRequest, signaling.OfferResponse{Error: "missing sdp"})
		return
	}
	if req.Training != "" && req.Training != "player" && req.Training != "bot" {
		writeJSON(w, http.StatusBadRequest, signaling.OfferResponse{Error: "invalid training role"})
		return
	}

	s.mu.Lock()
	var rm *room
	role := "host"
	switch {
	case req.Training != "":
		if req.Training == "bot" {
			role = "guest"
		}
		rm = s.rooms[trainingRoomKey]
		if rm == nil {
			rm = &room{code: trainingRoomKey, training: true}
			s.rooms[rm.code] = rm
		}
		for _, peer := range rm.peers {
			if peer.role == role {
				s.mu.Unlock()
				message := "Training bot is busy"
				if role == "guest" {
					message = "Training bot is already connected"
				}
				writeJSON(w, http.StatusConflict, signaling.OfferResponse{Error: message})
				return
			}
		}
	case req.Quick:
		// Quickmatch: pair with a client already waiting for an
		// opponent, otherwise wait for one. The first client becomes
		// the host (authoritative), the second the guest.
		for _, r := range s.rooms {
			if r.quick && len(r.peers) < maxPeersPerRoom {
				rm = r
				break
			}
		}
		if rm != nil {
			role = "guest"
		} else {
			rm = &room{code: s.newRoomCodeLocked(), quick: true}
			s.rooms[rm.code] = rm
		}
	case req.Create:
		rm = &room{code: s.newRoomCodeLocked()}
		s.rooms[rm.code] = rm
	default:
		role = "guest"
		code := strings.ToUpper(strings.TrimSpace(req.Room))
		rm = s.rooms[code]
		// Quickmatch rooms are transient and not addressable by code.
		if rm == nil || rm.quick || rm.training {
			s.mu.Unlock()
			writeJSON(w, http.StatusNotFound, signaling.OfferResponse{Error: "room not found"})
			return
		}
		if len(rm.peers) >= maxPeersPerRoom {
			s.mu.Unlock()
			writeJSON(w, http.StatusConflict, signaling.OfferResponse{Error: "room is full"})
			return
		}
	}
	p := &peer{role: role, dcs: make(map[string]*webrtc.DataChannel)}
	rm.peers = append(rm.peers, p)
	s.mu.Unlock()

	pc, err := s.api.NewPeerConnection(signaling.ICEConfiguration())
	if err != nil {
		s.teardown(rm, p)
		writeJSON(w, http.StatusInternalServerError, signaling.OfferResponse{Error: err.Error()})
		return
	}
	s.mu.Lock()
	if s.rooms[rm.code] != rm {
		s.mu.Unlock()
		_ = pc.Close()
		writeJSON(w, http.StatusGone, signaling.OfferResponse{Error: "opponent left"})
		return
	}
	p.pc = pc
	s.mu.Unlock()

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		label := dc.Label()
		s.mu.Lock()
		if s.rooms[rm.code] != rm {
			s.mu.Unlock()
			_ = dc.Close()
			return
		}
		p.dcs[label] = dc
		s.mu.Unlock()

		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			s.relay(rm, p, label, msg)
		})
		if label == "ctrl" {
			dc.OnOpen(func() {
				if rm.training {
					s.notifyTrainingReady(rm)
				} else {
					s.notifyPeerJoined(rm, p)
				}
			})
			if rm.training {
				dc.OnClose(func() { s.teardown(rm, p) })
			}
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
		writeJSON(w, http.StatusBadRequest, signaling.OfferResponse{Error: "bad offer: " + err.Error()})
		return
	}

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		s.teardown(rm, p)
		writeJSON(w, http.StatusInternalServerError, signaling.OfferResponse{Error: err.Error()})
		return
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		s.teardown(rm, p)
		writeJSON(w, http.StatusInternalServerError, signaling.OfferResponse{Error: err.Error()})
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

	kind := "room"
	roomCode := rm.code
	if rm.quick {
		kind = "quickmatch"
	} else if rm.training {
		kind = "training"
		roomCode = ""
	}
	log.Printf("%s %s: %s connected", kind, rm.code, role)
	writeJSON(w, http.StatusOK, signaling.OfferResponse{
		SDP:  pc.LocalDescription().SDP,
		Role: role,
		Room: roomCode,
	})
}

// relay forwards a message from one peer to the other peer's channel
// with the same label, so "ctrl" stays reliable and "game" stays
// unreliable/unordered end to end.
func (s *relayServer) relay(rm *room, from *peer, label string, msg webrtc.DataChannelMessage) {
	s.mu.Lock()
	if s.rooms[rm.code] != rm {
		s.mu.Unlock()
		return
	}
	if rm.training && from.role == "guest" && label == "ctrl" && msg.IsString &&
		string(msg.Data) == `{"type":"training_wait"}` {
		from.waitingForPlayer = true
		s.mu.Unlock()
		s.notifyTrainingReady(rm)
		return
	}
	var dc *webrtc.DataChannel
	for _, p := range rm.peers {
		if p != from {
			dc = p.channel(label)
		}
	}
	s.mu.Unlock()

	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	if msg.IsString {
		_ = dc.SendText(string(msg.Data))
	} else {
		_ = dc.Send(msg.Data)
	}
}

// notifyTrainingReady pairs the waiting bot with a player whose control
// channel is open, so the bot's first reset can reach the browser.
func (s *relayServer) notifyTrainingReady(rm *room) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rooms[rm.code] != rm || len(rm.peers) != maxPeersPerRoom {
		return
	}
	for _, peer := range rm.peers {
		if dc := peer.channel("ctrl"); dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
			return
		}
	}
	for _, peer := range rm.peers {
		if peer.waitingForPlayer && peer.channel("ctrl").SendText(`{"type":"training_ready"}`) == nil {
			peer.waitingForPlayer = false
		}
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
	if v := os.Getenv("PONG_ADDR"); v != "" {
		addr = v
	}
	port := addr[strings.LastIndex(addr, ":")+1:]

	log.Printf("Serving Pong on %s", addr)
	for _, ip := range lanIPv4s() {
		log.Printf("On your local network: http://%s", net.JoinHostPort(ip, port))
	}
	log.Printf("WebRTC ICE UDP ports: %d-%d (must be reachable by players)", iceUDPPortMin, iceUDPPortMax)
	log.Printf("STUN servers: %s", strings.Join(signaling.STUNURLs(), ", "))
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
