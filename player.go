package pong

import "github.com/hajimehoshi/ebiten/v2"

type Player struct {
	image    *ebiten.Image
	x, y, dy float64
	up, down ebiten.Key
	lastKey  string
	score    int

	// remote is true when the paddle position is set by the network opponent.
	remote bool
}

func speedBonus(p *Player, pressing ebiten.Key, bonus float64) {
	if p.lastKey == pressing.String() {
		p.dy = min(p.dy+bonus, maxMultiplier)
	} else {
		p.dy = 1
	}
}

func InitPlayer(image *ebiten.Image, up, down ebiten.Key, x float64) *Player {
	return &Player{image: image, x: x, up: up, down: down}
}

// clampPaddleY centers a paddle of the given height on y and keeps it on
// screen.
func clampPaddleY(y, height float64) float64 {
	return max(0, min(y-height/2, float64(screenHeight)-height))
}

// track centers the paddle on y, keeping it on screen. It is how the touch UI
// positions a paddle: the finger is the paddle's center.
func (p *Player) track(y float64) {
	if p.remote {
		return
	}
	height := float64(p.image.Bounds().Dy())
	p.y = clampPaddleY(y, height)
	p.dy = 1
	p.lastKey = ""
}

func (p *Player) Move() {
	paddleHeight := float64(p.image.Bounds().Dy())

	if p.remote {
		// Position comes from the network; only keep it on screen.
	} else if ebiten.IsKeyPressed(p.up) {
		speedBonus(p, ebiten.KeyW, acceleration)
		p.y -= paddleSpeed * p.dy
		p.lastKey = ebiten.KeyW.String()

	} else if ebiten.IsKeyPressed(p.down) {
		speedBonus(p, ebiten.KeyS, acceleration)
		p.y += paddleSpeed * p.dy
		p.lastKey = ebiten.KeyS.String()

	} else {
		p.lastKey = ""
		p.dy = 1
	}

	p.y = max(0, min(
		p.y,
		screenHeight-paddleHeight,
	))
}
