# Deploy on henzserver

Pong runs on `henzserver` at <https://games.henzmiguel.dev>, following the same
shape as the other apps: a Docker Compose stack in `/opt/<app>`, a Caddy site
file in `/etc/caddy/apps/`, and the Cloudflare Tunnel in front of Caddy.

```text
browser ──https──> Cloudflare ──tunnel──> Caddy 127.0.0.1:8080 ──> relay 127.0.0.1:8084
                                                                   ├─ serves web/ (wasm client)
                                                                   └─ POST /api/offer (pairing)
browser ──udp 40000-40499──────────────> relay (WebRTC: ICE/DTLS/SCTP)
```

Two details differ from the other applications, both caused by the relay
terminating WebRTC itself:

- **`network_mode: host`.** Pion advertises the host's own interfaces as ICE
  candidates. Published ports on a bridge network would advertise unreachable
  `172.x` addresses, and the media path is UDP, which Docker's proxy does not
  forward well. With host networking the container's UDP sockets are the
  host's.
- **Fixed ICE UDP range (`iceUDPPortMin`/`iceUDPPortMax` in `server/main.go`,
  currently 40000-40499).** Random ephemeral ports cannot be allowlisted in
  ufw. Change the constants and the firewall rule together.

Because `network_mode: host` shares the host's port space, the relay cannot
listen on `:8080` (Caddy owns it). `PONG_ADDR` moves HTTP to `127.0.0.1:8084`,
which is only reachable through Caddy.

The Cloudflare Tunnel only carries HTTPS and the signaling POST. WebRTC media
goes from the browser straight to the server over UDP, using the public
addresses both sides discover through STUN (`stun.l.google.com`, overridable
with `PONG_STUN`). For that reason the UDP range is open to the internet rather
than only to the LAN: without a reachable reflexive candidate, players outside
the LAN pair and then never connect. This does not work behind CGNAT or a
symmetric NAT; TURN would be the next step there.

## Installation

The image serves the whole PWA from `/app/web` (`index.html`,
`manifest.webmanifest`, `sw.js`, the icons, and the wasm client it builds), so
nothing extra has to be installed on the host.

Run these commands on the server as root (`sudo -i`). Copy this repository to
`/opt/games/src` first (the server has no copy of it):

```bash
mkdir -p /opt/games
cd /opt/games
# Built on the host: the image is tagged locally, not pulled from a registry.
docker build -t games:20261116 /opt/games/src
cp /opt/games/src/compose.prod.yaml /opt/games/compose.yaml
```

Set `image:` in `/opt/games/compose.yaml` to the local tag `games:20261116`
(a locally built image is never pulled, so `docker compose pull` must be
skipped). Then:

```bash
cd /opt/games
docker compose config --quiet
docker compose up -d

# Publish the site through Caddy.
cp /opt/games/src/games.caddy /etc/caddy/apps/games.caddy
caddy validate --config /etc/caddy/Caddyfile
systemctl reload caddy

# Let players' browsers reach the relay's UDP ports. Not restricted to the LAN:
# the reflexive candidate is the router's public address, and the mapping only
# exists while the relay keeps sending from those ports.
ufw allow 40000:40499/udp
```

In the Cloudflare Tunnel, `games.henzmiguel.dev` points to
`http://127.0.0.1:8080`. HTTPS is terminated at Cloudflare.

## Updating

Rebuild with a new tag and recreate only this service:

```bash
docker build -t games:20261117 /opt/games/src
cd /opt/games
sed -i 's|image: games:.*|image: games:20261117|' compose.yaml
docker compose up -d games
```

Keep the previous tag around until the new container answers
(`curl -sf -o /dev/null http://127.0.0.1:8084/`); `docker image rm` it after
that.

Pushing to `main` also builds `ghcr.io/henzmiguel/games:latest` through the
workflow in `.github/workflows/docker.yml`. Switching the deployed stack to
that image means replacing `compose.yaml` with `compose.prod.yaml`.

## Verification

From the server:

```bash
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8084/           # 200
curl -s -o /dev/null -w '%{http_code}\n' -X POST -d '{}' \
     http://127.0.0.1:8084/api/offer                                      # 400
curl -sI https://games.henzmiguel.dev/pong.wasm | grep -i content-type     # application/wasm
docker logs --tail 20 games
```
From a machine on the LAN, open <https://games.henzmiguel.dev> in two browsers
(or two devices), press `K` (quick match) in both, and both should end up in
the same match within a second or two. If the two clients stay on
"Searching for opponent…", signaling is broken; if the room pairs but the
match never starts, the UDP range is not reaching the relay.

That manual check is automated. The relay only listens on loopback, so tunnel
the port first and point the tests at it:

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
  golang:1.27.1-alpine go test -v -run TestGathersPublicCandidate ./server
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

`docker build -t games:dev . && docker run --rm --network host \
-e PONG_ADDR=127.0.0.1:8084 games:dev` reproduces the deployment, including the
UDP behaviour. `go run ./server` (no Docker) still listens on `:8080` and is
what `go test ./...` uses.
