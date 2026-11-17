//go:build js

package game

import "syscall/js"

// offerURL returns the signaling endpoint. This file exists only because the
// browser must read location.origin through syscall/js; the WebRTC stack itself
// is shared (see net.go).
//
// It resolves the endpoint against the origin that served the page, so LAN play
// works from any host the relay runs on.
func offerURL() string {
	return js.Global().Get("location").Get("origin").String() + "/api/offer"
}
