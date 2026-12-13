package game

// End-to-end test of the client netcode against the real relay server,
// started as a subprocess on localhost:8080.

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/henzmiguel/games/games/internal/signaling"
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
	startRelay(t)

	// Host creates a room.
	host, role, room, err := connect(signaling.OfferRequest{Room: "", Create: true, Quick: false})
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
	guest, role, _, err := connect(signaling.OfferRequest{Room: room, Create: false, Quick: false})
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

// repoRoot is the module root, two directories above this package. The relay
// is built from and runs in it, because it serves ./web relative to its
// working directory.
const repoRoot = "../.."

// startRelay launches the real relay server on localhost:8080 for the
// duration of the test.
func startRelay(t *testing.T) {
	t.Helper()

	// PONG_TEST_RELAY runs the tests against an already running relay, e.g.
	// a deployment reached through an SSH tunnel:
	//
	//	PONG_TEST_RELAY=http://127.0.0.1:8080 go test -run QuickMatch ./internal/game
	if v := os.Getenv("PONG_TEST_RELAY"); v != "" {
		t.Setenv("PONG_RELAY", v)
		return
	}

	// The relay hardcodes :8080; skip if something else owns it.
	if c, err := net.Dial("tcp", "localhost:8080"); err == nil {
		c.Close()
		t.Skip("port 8080 already in use")
	}

	// Build the relay instead of using "go run": go run spawns the real
	// server as a child process, so killing it would leave an orphan
	// holding port 8080 and break later runs.
	bin := filepath.Join(t.TempDir(), "relay")
	build := exec.Command("go", "build", "-o", bin, "./cmd/server")
	build.Dir = repoRoot
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build relay: %v\n%s", err, out)
	}

	srv := exec.Command(bin)
	// The relay serves ./web relative to its working directory.
	srv.Dir = repoRoot
	if err := srv.Start(); err != nil {
		t.Fatalf("start relay: %v", err)
	}
	t.Cleanup(func() {
		_ = srv.Process.Kill()
		_ = srv.Wait()
	})

	// Wait for the relay to accept connections.
	for range 100 {
		if c, err := net.Dial("tcp", "localhost:8080"); err == nil {
			c.Close()
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("relay did not start listening")
}

func TestQuickMatchEndToEnd(t *testing.T) {
	startRelay(t)

	// First client waits for an opponent and becomes the host.
	host, role, room, err := connect(signaling.OfferRequest{Room: "", Create: false, Quick: true})
	if err != nil {
		t.Fatalf("first quickmatch connect: %v", err)
	}
	t.Cleanup(host.close)
	if role != "host" {
		t.Fatalf("first role = %q, want host", role)
	}

	// Second client is paired with it as the guest.
	guest, role, guestRoom, err := connect(signaling.OfferRequest{Room: "", Create: false, Quick: true})
	if err != nil {
		t.Fatalf("second quickmatch connect: %v", err)
	}
	t.Cleanup(guest.close)
	if role != "guest" {
		t.Fatalf("second role = %q, want guest", role)
	}
	if guestRoom != room {
		t.Fatalf("rooms differ: %q vs %q", guestRoom, room)
	}

	// The host is told to start, exactly like a code join.
	waitFor(t, host, (*netConn).recv, msgPeerJoined, "peer_joined")

	// And gameplay traffic flows both ways.
	guest.sendGame(marshalMsg(inputMsg{Type: msgInput, Y: 7}))
	waitFor(t, host, (*netConn).recvGame, msgInput, "input message")
	host.sendGame(marshalMsg(stateMsg{Type: msgState, BX: 3, BY: 4}))
	waitFor(t, guest, (*netConn).recvGame, msgState, "state message")
}
