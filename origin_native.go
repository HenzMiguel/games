//go:build !js

package main

import "os"

// offerURL points native builds at the relay server. Override with the
// PONG_RELAY environment variable, e.g.:
//
//	PONG_RELAY=http://192.168.0.10:8080 ./games
func offerURL() string {
	base := os.Getenv("PONG_RELAY")
	if base == "" {
		base = "http://localhost:8080"
	}
	return base + "/api/offer"
}
