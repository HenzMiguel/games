// pong-env serves a headless Pong match per WebRTC data channel.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/henzmiguel/games/games/internal/pong"
	"github.com/pion/webrtc/v4"
)

const channelLabel = "gymnasium-v1"

func opponentAction(m *pong.Match) pong.Action {
	target := float64(pong.Height) / 2
	if m.Ball.DX < 0 && m.Ball.X < pong.Width*0.65 {
		target = m.Ball.Y
	}
	offset := target - (m.Left.Y + pong.PaddleHeight/2)
	switch {
	case offset < -20:
		return pong.Up
	case offset > 20:
		return pong.Down
	default:
		return pong.Stay
	}
}

func attachPong(pc *webrtc.PeerConnection, channel *webrtc.DataChannel) {
	if channel.Label() != channelLabel || !channel.Ordered() ||
		channel.MaxRetransmits() != nil || channel.MaxPacketLifeTime() != nil {
		_ = channel.Close()
		return
	}

	var match pong.Match
	env := pong.NewTrainingSession(&match)
	selfPlay := false
	channel.OnClose(func() { _ = pc.Close() })
	channel.OnMessage(func(msg webrtc.DataChannelMessage) {
		var req pong.TrainingRequest
		var reply pong.TrainingResponse
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			reply = pong.TrainingResponse{ID: req.ID, Error: "invalid environment request"}
		} else {
			if req.Method == "reset" && (len(req.Options) == 0 ||
				(len(req.Options) == 1 && string(req.Options["self_play"]) == "true")) {
				selfPlay = len(req.Options) == 1
				match.SetAlternatingServes(selfPlay)
				req.Options = nil
			}
			left := opponentAction(&match)
			if req.Method == "step" && (selfPlay != (req.LeftAction != nil) ||
				(selfPlay && (*req.LeftAction < pong.Stay || *req.LeftAction > pong.Down))) {
				reply = pong.TrainingResponse{ID: req.ID, Error: "self-play requires a left action from 0 to 2"}
			} else {
				if selfPlay && req.LeftAction != nil {
					left = *req.LeftAction
				}
				reply = env.Handle(req, left)
			}
		}
		data, err := json.Marshal(reply)
		if err != nil {
			log.Printf("encode environment reply: %v", err)
			return
		}
		if err := channel.SendText(string(data)); err != nil {
			log.Printf("send environment reply: %v", err)
		}
	})
}

func offer(w http.ResponseWriter, r *http.Request) {
	var description webrtc.SessionDescription
	body := http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(body).Decode(&description); err != nil || description.Type != webrtc.SDPTypeOffer {
		http.Error(w, "expected a WebRTC SDP offer", http.StatusBadRequest)
		return
	}

	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	answered := false
	defer func() {
		if !answered {
			_ = pc.Close()
		}
	}()
	pc.OnDataChannel(func(channel *webrtc.DataChannel) { attachPong(pc, channel) })

	// Release peers that submit an offer and never finish establishing ICE.
	connectTimer := time.AfterFunc(30*time.Second, func() { _ = pc.Close() })
	defer func() {
		if !answered {
			connectTimer.Stop()
		}
	}()
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateConnected, webrtc.PeerConnectionStateClosed:
			connectTimer.Stop()
		case webrtc.PeerConnectionStateFailed:
			connectTimer.Stop()
			go pc.Close()
		}
	})

	if err = pc.SetRemoteDescription(description); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(answer); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	select {
	case <-gathered:
	case <-ctx.Done():
		http.Error(w, "ICE gathering timed out", http.StatusGatewayTimeout)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	answered = json.NewEncoder(w).Encode(pc.LocalDescription()) == nil
}

func main() {
	address := flag.String("listen", "127.0.0.1:8085", "HTTP signaling listen address")
	flag.Parse()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /offer", offer)
	server := &http.Server{
		Addr: *address, Handler: mux, ReadTimeout: 5 * time.Second, WriteTimeout: 15 * time.Second,
	}
	log.Printf("Pong training peer signaling at %s/offer", *address)
	log.Fatal(server.ListenAndServe())
}
