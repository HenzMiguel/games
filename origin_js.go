//go:build js

package main

import "syscall/js"

// offerURL resolves the signaling endpoint against the origin that
// served the page, so LAN play works from any host the relay runs on.
func offerURL() string {
	return js.Global().Get("location").Get("origin").String() + "/api/offer"
}
