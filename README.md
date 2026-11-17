# Pong

Pong in Go with [Ebiten](https://ebitengine.org), playable on the same keyboard
or over the network. The network game uses WebRTC data channels: each client
terminates a peer connection at the relay server, which forwards messages
between the two peers of a room, so `ctrl` stays reliable/ordered and `game`
stays unreliable/unordered end to end. The same code runs natively and in the
browser (`js/wasm` delegates to the browser's `RTCPeerConnection`).

**Online at <https://games.henzmiguel.dev>** — see the networking note below.

## Controls

| Mode | Keys |
| --- | --- |
| Menu | `H` host a game (room code) · `J` join by code · `K` quick match · `L` local 2 players |
| Join | type the 4-character code, `Enter` to connect, `Esc` to go back |
| Playing | P1 `↑`/`↓`, P2 `↑`/`↓` (guest) or `←`/`→` (local 2P) · `Esc` to leave |
| Game over | `R` rematch · `Esc` menu |

First to 3 points wins. Quick match pairs two waiting players automatically; the
first one is the host (authoritative P1), the second the guest (P2). Each player
is authoritative over their own paddle, so neither waits a round trip to see it
move.

## Run locally

```bash
go run ./cmd/server      # serves web/ and the relay on http://localhost:8080
```

Open <http://localhost:8080> in two tabs and use quick match. For the native
build:

```bash
go run ./cmd/pong        # talks to http://localhost:8080
PONG_RELAY=http://192.168.0.10:8080 go run ./cmd/pong
```

Both builds run the same client: `net.go` wires pion/webrtc on every platform
(natively its own ICE/DTLS/SCTP stack, on `js/wasm` the browser's
`RTCPeerConnection`). The two `origin_*.go` files are not a second networking
path; they only resolve the signaling URL, which cannot come from the same
place in both builds. The browser must use the page origin (`location.origin`),
because wasm `net/http` needs an absolute URL and a page has no environment,
while the desktop build reads `PONG_RELAY` and defaults to
`http://localhost:8080`. Only the `syscall/js` import needs a build tag, which
is why the lookup lives in two small files.

## Build the browser client

```bash
GOOS=js GOARCH=wasm go build -o web/pong.wasm ./cmd/pong
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" web/
```

`web/pong.wasm` is committed so the relay can serve the game without a build
step; the Docker image rebuilds it from source instead.

## Test

```bash
go test ./...
```

`internal/game/net_test.go` starts the real relay and connects two clients
through it; `cmd/server/relay_test.go` covers the relay's pairing rules. To
smoke-test a running deployment instead of spawning a relay:

```bash
PONG_TEST_RELAY=http://127.0.0.1:8080 go test -run 'Connect|QuickMatch' ./internal/game
```

## Networking note

The relay terminates WebRTC itself, so media flows over UDP directly between
each browser and the server, not through the Cloudflare Tunnel. Both sides use
public STUN servers (`PONG_STUN` overrides the list in `net.go` and
`cmd/server/main.go`) to learn their public address, which is what lets a player on
another network connect: each side sends to the other's reflexive candidate and
the routers' mappings keep the path open.

Without STUN each side only offers host candidates — the server advertises
`192.168.0.129`, the browser advertises its own private or mDNS address — so
there is no candidate pair that can be checked across networks. Pairing
succeeds (it is plain HTTP through the tunnel) and then the data channel never
opens, which is exactly the "both players waiting, match never starts" symptom.

Three things still have to hold for play outside the LAN:

- the server's router must not be behind CGNAT (a public IPv4 in the
  `100.64.0.0/10` range) and must not use a symmetric NAT, or the reflexive
  candidate is not reachable;
- the ICE UDP range (`40000-40499`, `cmd/server/main.go`) must reach the server —
  `ufw allow 40000:40499/udp`, plus port forwarding if the packets must cross
  the router;
- any address the two peers can share: IPv6 works directly when both sides have
  it, which is why the relay gathers IPv6 candidates too.

## Deploy

See [DEPLOY.md](DEPLOY.md) for the server layout (`/opt/games`, the Compose
stack, the Cloudflare Tunnel, firewall rules).

## Structure

```text
.
├── cmd/
│   ├── pong/               # desktop and wasm entry point (RunGame)
│   └── server/             # relay: static files + POST /api/offer pairing
├── internal/
│   └── game/               # the game itself, imported by cmd/pong
│       ├── game.go         # state machine, update, rendering
│       ├── net.go          # WebRTC client: signaling + data channels
│       ├── origin_js.go    # signaling URL from location.origin (browser)
│       ├── origin_native.go # signaling URL from PONG_RELAY (desktop)
│       ├── protocol.go     # message types
│       ├── ball.go, player.go  # sprites and movement
│       └── assets/         # embedded sprites (+ svg/ source art)
└── web/                    # index.html, wasm_exec.js, pong.wasm
```
