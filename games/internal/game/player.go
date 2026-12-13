package game

import (
	"github.com/hajimehoshi/ebiten/v2"
	"github.com/henzmiguel/games/games/internal/pong"
)

type playerControls struct {
	up, down ebiten.Key
	remote   bool
}

func (p playerControls) action() pong.Action {
	switch {
	case p.remote:
		return pong.KeepPosition
	case ebiten.IsKeyPressed(p.up):
		return pong.Up
	case ebiten.IsKeyPressed(p.down):
		return pong.Down
	default:
		return pong.Stay
	}
}
