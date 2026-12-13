# Deploy on henzserver

Pong runs on `henzserver` at <https://games.henzmiguel.dev>: a Docker Compose
stack in `/opt/games` built from this repository's `Dockerfile`. The
Cloudflare Tunnel points at Caddy on `127.0.0.1:8080`, which proxies the
public hostname to the relay on `127.0.0.1:8084`.

```text
browser ──https──> Cloudflare ──tunnel──> Caddy 127.0.0.1:8080
                                          └─ games.henzmiguel.dev -> relay 127.0.0.1:8084
                                             ├─ serves web/ (wasm client)
                                             └─ POST /api/offer (pairing)
browser ──udp 40000-40499────────────> relay (WebRTC: ICE/DTLS/SCTP)
```

Two details shape the container, both caused by the relay terminating WebRTC
itself:

- **`network_mode: host`.** Pion advertises the host's own interfaces as ICE
  candidates. Published ports on a bridge network would advertise unreachable
  `172.x` addresses, and the media path is UDP, which Docker's proxy does not
  forward well. With host networking the container's UDP sockets are the
  host's.
- **Fixed ICE UDP range (`iceUDPPortMin`/`iceUDPPortMax` in `cmd/server/main.go`,
  currently 40000-40499).** Random ephemeral ports cannot be allowlisted in
  ufw. Change the constants and the firewall rule together.

With host networking the relay owns its listen address on the host. The
deployed Compose file uses `PONG_ADDR=127.0.0.1:8084`, so the relay is not
reachable from the LAN; Caddy listens on `127.0.0.1:8080` and proxies the
public hostname to it.

The Cloudflare Tunnel only carries HTTPS and the signaling POST. WebRTC media
goes from the browser straight to the server over UDP, using the public
addresses both sides discover through STUN (`stun.l.google.com`, overridable
with `PONG_STUN`). For that reason the UDP range is open to the internet rather
than only to the LAN: without a reachable reflexive candidate, players outside
the LAN pair and then never connect. This does not work behind CGNAT or a
symmetric NAT; TURN would be the next step there.

## Installation

The image builds the wasm client and serves it from `/app/web`, so nothing
extra has to be installed on the host.

Run these commands on the server as root (`sudo -i`). Copy this repository to
`/opt/games/src` first (the server has no copy of it):

```bash
mkdir -p /opt/games
cd /opt/games
docker compose -f src/compose.prod.yaml up -d --build
```

Copy `games.caddy` to `/etc/caddy/apps/games.caddy`, then validate and reload
Caddy. The Cloudflare Tunnel already routes `*.henzmiguel.dev` to
`http://127.0.0.1:8080`; HTTPS is terminated at Cloudflare.

```bash
cp games.caddy /etc/caddy/apps/games.caddy
caddy validate --config /etc/caddy/Caddyfile
systemctl reload caddy
```

Open the WebRTC UDP range so players' browsers can reach the relay. Not
restricted to the LAN: the reflexive candidate is the router's public address,
and the mapping only exists while the relay keeps sending from those ports.

```bash
ufw allow 40000:40499/udp
```

## Updating

The live Compose file is `/opt/games/compose.yaml`. Build the new image in
`/opt/games/src`, tag it, update the `image:` field in the live Compose file,
and recreate the service:

```bash
cd /opt/games/src
git pull
docker compose -f compose.prod.yaml build
docker tag games:local "games:$(date +%Y%m%d)"

# Edit /opt/games/compose.yaml and set image: to the new tag, then:
cd /opt/games
docker compose up -d games
```

The previous image stays available for a rollback until it is removed with
`docker image rm`.

## Verification

From the server:

```bash
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8084/           # 200
curl -s -o /dev/null -w '%{http_code}\n' -X POST -d '{}' \
     http://127.0.0.1:8084/api/offer                                      # 400
curl -s -o /dev/null -w '%{http_code}\n' \
     -H 'Host: games.henzmiguel.dev' http://127.0.0.1:8080/              # 200
curl -sI https://games.henzmiguel.dev/pong.wasm | grep -i content-type     # application/wasm
docker logs --tail 20 games
```
From a machine on the LAN, open <https://games.henzmiguel.dev> in two browsers
(or two devices), press `K` (quick match) in both, and both should end up in
the same match within a second or two. If the two clients stay on
"Searching for opponent…", signaling is broken; if the room pairs but the
match never starts, the UDP range is not reaching the relay.

That manual check is automated. If the relay binds loopback only, tunnel the
port first, then point the tests at it:

```bash
ssh -N -L 8084:127.0.0.1:8084 henz@henzserver &
PONG_TEST_RELAY=http://127.0.0.1:8084 go test -run 'Connect|QuickMatch' .
```

This exercises the deployed container, the pairing endpoint and the UDP range
(the client is on the LAN, so its ICE candidates must survive ufw).

To confirm the server can reach STUN and therefore advertise a public
candidate, run the opt-in gathering test (in the build container on the server,
which has no Go toolchain of its own):

```bash
docker run --rm --network host -e PONG_TEST_STUN=1 -e GOCACHE=/tmp/gocache \
  -e GOPATH=/tmp/gopath -v /opt/games/src:/src -w /src \
  golang:1.27.1-alpine go test -v -run TestGathersPublicCandidate ./cmd/server
```

A pass prints a `typ srflx` candidate with the router's public address. The port
in that candidate must be inside the ICE range, and the mapping only lives while
the relay keeps sending from it.

The last two log lines of a successful pairing look like:

```text
quickmatch ABCD: host connected (1/2 peers)
quickmatch ABCD: guest connected (2/2 peers)
```

## Local parity

`docker compose -f compose.prod.yaml up --build` runs exactly what the
deployment runs, including host networking and the UDP behaviour. `go run
./cmd/server` (no Docker) listens on `:8080` too and is what `go test ./...`
uses.
