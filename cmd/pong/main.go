// Command pong runs Pong on the desktop, or in the browser when built with
// GOOS=js GOARCH=wasm. Mobile builds use the mobile package instead.
package main

import (
	"log"

	"github.com/hajimehoshi/ebiten/v2"

	pong "github.com/henzmiguel/games"
)

func main() {
	ebiten.SetWindowSize(pong.WindowWidth, pong.WindowHeight)
	ebiten.SetWindowTitle("Pong")
	ebiten.SetWindowResizingMode(ebiten.WindowResizingModeEnabled)

	if err := ebiten.RunGame(pong.New()); err != nil {
		log.Fatal(err)
	}
}
