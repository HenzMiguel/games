package main

// End-to-end test of the client netcode against the real relay server,
// started as a subprocess on localhost:8080.

import (
	"net"
	"os/exec"
	"testing"
	"time"
)

// waitFor polls recv until a message of the wanted type arrives.
func waitFor(t *testing.T, n *netConn, drain func(*netConn) []string, msgType, what string) string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		for _, raw := range drain(n) {
			if typeOf(raw) == msgType {
				return raw
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
	return ""
}

func TestConnectEndToEnd(t *testing.T) {
	// The relay hardcodes :8080; skip if something else owns it.
	if c, err := net.Dial("tcp", "localhost:8080"); err == nil {
		c.Close()
		t.Skip("port 8080 already in use")
	}

	srv := exec.Command("go", "run", "./server")
	srv.Dir = "."
	if err := srv.Start(); err != nil {
		t.Fatalf("start relay: %v", err)
	}
	t.Cleanup(func() {
		_ = srv.Process.Kill()
		_ = srv.Wait()
	})

	// Wait for the relay to accept connections.
	up := false
	for range 100 {
		if c, err := net.Dial("tcp", "localhost:8080"); err == nil {
			c.Close()
			up = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !up {
		t.Fatal("relay did not start listening")
	}

	// Host creates a room.
	host, role, room, err := connect("", true)
	if err != nil {
		t.Fatalf("host connect: %v", err)
	}
	t.Cleanup(host.close)
	if role != "host" {
		t.Fatalf("role = %q, want host", role)
	}
	if len(room) != 4 {
		t.Fatalf("room = %q, want 4 chars", room)
	}

	// Guest joins.
	guest, role, _, err := connect(room, false)
	if err != nil {
		t.Fatalf("guest connect: %v", err)
	}
	t.Cleanup(guest.close)
	if role != "guest" {
		t.Fatalf("role = %q, want guest", role)
	}

	// Host is told about the guest on the reliable channel.
	waitFor(t, host, (*netConn).recv, msgPeerJoined, "peer_joined")

	// Game channel, guest -> host.
	guest.sendGame(marshalMsg(inputMsg{Type: msgInput, Y: 42}))
	waitFor(t, host, (*netConn).recvGame, msgInput, "input message")

	// Game channel, host -> guest.
	host.sendGame(marshalMsg(stateMsg{Type: msgState, BX: 1, BY: 2}))
	waitFor(t, guest, (*netConn).recvGame, msgState, "state message")

	// Control channel, host -> guest.
	if !host.send(marshalMsg(simpleMsg{Type: msgStart})) {
		t.Fatal("host send returned false")
	}
	waitFor(t, guest, (*netConn).recv, msgStart, "start message")

	// Guest leaves; the host is notified on the reliable channel.
	guest.close()
	waitFor(t, host, (*netConn).recv, msgPeerLeft, "peer_left")
}
