// Package signaling defines the offer exchange and ICE configuration shared by
// the relay and the game client.
package signaling

import (
	"os"
	"strings"

	"github.com/pion/webrtc/v4"
)

type OfferRequest struct {
	SDP      string `json:"sdp"`
	Room     string `json:"room"`
	Create   bool   `json:"create"`
	Quick    bool   `json:"quick"`
	Training string `json:"training,omitempty"`
}

type OfferResponse struct {
	SDP   string `json:"sdp,omitempty"`
	Role  string `json:"role,omitempty"`
	Room  string `json:"room,omitempty"`
	Error string `json:"error,omitempty"`
}

// STUNURLs uses PONG_STUN when set, or public servers so peers can discover
// their public addresses when they are on different networks.
func STUNURLs() []string {
	var urls []string
	for _, url := range strings.Split(os.Getenv("PONG_STUN"), ",") {
		if url = strings.TrimSpace(url); url != "" {
			urls = append(urls, url)
		}
	}
	if len(urls) > 0 {
		return urls
	}
	return []string{
		"stun:stun.l.google.com:19302",
		"stun:stun1.l.google.com:19302",
	}
}

func ICEConfiguration() webrtc.Configuration {
	return webrtc.Configuration{
		ICEServers: []webrtc.ICEServer{{URLs: STUNURLs()}},
	}
}
