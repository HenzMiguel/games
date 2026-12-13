# syntax=docker/dockerfile:1

# The image contains both halves of the deployment: the WebAssembly client
# (web/) and the relay server that serves it and pairs peers.

FROM golang:1.27.1-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
# The wasm client embeds assets/ and is rebuilt here so the shipped client
# always matches the relay; wasm_exec.js comes from the same toolchain.
RUN CGO_ENABLED=0 GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o games/web/pong.wasm ./games/cmd/pong && \
    cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" games/web/wasm_exec.js && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/pong-relay ./games/cmd/server

FROM alpine:3.20
RUN apk add --no-cache ca-certificates && \
    addgroup -S app && adduser -S app -G app

WORKDIR /app
COPY --from=build /out/pong-relay ./pong-relay
# The relay serves the static client from ./web, relative to its cwd.
COPY --from=build /src/games/web ./web

USER app

ENV PONG_ADDR=:8080
EXPOSE 8080

ENTRYPOINT ["./pong-relay"]
