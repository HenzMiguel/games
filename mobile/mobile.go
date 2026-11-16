// Package mobile exposes Pong to gomobile. Build the shared library with:
//
//	ebitenmobile bind -target android -javapkg dev.henzmiguel -o pong.aar ./mobile
//	ebitenmobile bind -target ios -o Pong.xcframework ./mobile
//
// See MOBILE.md. Do not call ebiten.RunGame on mobile: the generated view
// class runs the game loop.
package mobile

import (
	"github.com/hajimehoshi/ebiten/v2/mobile"

	pong "github.com/henzmiguel/games"
)

func init() {
	mobile.SetGame(pong.New())
}

// Dummy is a dummy exported function: gomobile does not compile a package
// without exported functions.
func Dummy() {}
