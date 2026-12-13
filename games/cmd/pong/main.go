// Command pong runs Pong on the desktop, or in the browser when built with
// GOOS=js GOARCH=wasm.
package main

import (
	"log"

	"github.com/hajimehoshi/ebiten/v2"

	"github.com/henzmiguel/games/games/internal/game"
)

func main() {
	ebiten.SetWindowSize(game.WindowWidth, game.WindowHeight)
	ebiten.SetWindowTitle("Pong")
	ebiten.SetWindowResizingMode(ebiten.WindowResizingModeEnabled)

	if err := ebiten.RunGame(game.New()); err != nil {
		log.Fatal(err)
	}
}
