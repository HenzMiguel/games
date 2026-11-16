//go:build android || ios

package pong

import "os"

// offerURL points mobile builds at the deployed relay, which is reachable over
// the internet unlike the desktop default of localhost. PONG_RELAY overrides
// it, e.g. to test against a local `go run ./server` over USB.
func offerURL() string {
	base := os.Getenv("PONG_RELAY")
	if base == "" {
		base = "https://games.henzmiguel.dev"
	}
	return base + "/api/offer"
}
