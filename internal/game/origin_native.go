//go:build !js

package game

import "os"

// offerURL returns the signaling endpoint for native desktop builds. This file
// exists only because the desktop cannot read location.origin; the WebRTC stack
// itself is shared (see net.go). Override the relay with the PONG_RELAY
// environment variable, e.g.:
//
//	PONG_RELAY=http://192.168.0.10:8080 ./pong
func offerURL() string {
	base := os.Getenv("PONG_RELAY")
	if base == "" {
		base = "http://localhost:8080"
	}
	return base + "/api/offer"
}
