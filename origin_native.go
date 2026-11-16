//go:build !js && !android && !ios

package pong

import "os"

// offerURL points native desktop builds at the relay server. Override with the
// PONG_RELAY environment variable, e.g.:
//
//	PONG_RELAY=http://192.168.0.10:8080 ./pong
func offerURL() string {
	base := os.Getenv("PONG_RELAY")
	if base == "" {
		base = "http://localhost:8080"
	}
	return base + "/api/offer"
}
