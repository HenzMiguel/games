package game

import (
	"math/rand/v2"

	"github.com/hajimehoshi/ebiten/v2"
)

type Ball struct {
	image        *ebiten.Image
	x, y, dx, dy float64
}

func InitBall(image *ebiten.Image, height, width int) *Ball {
	ball := &Ball{image, 0, 0, 0, 0}
	ball.Reset(height, width)
	return ball
}

func (b *Ball) Reset(screenHeight, screenWidth int) {
	x := float64(screenWidth) / 2
	y := float64(screenHeight) / 2

	b.x, b.y, b.dx, b.dy = x, y, 5+rand.Float64()*2, 5+rand.Float64()*2
}

// Checks if the ball made a point. If it made for the left player, then it'll return -1 else +1
func (b *Ball) CheckPosition(screenHeight, screenWidth int) int {
	x, y := b.x+b.dx, b.y+b.dy
	radius := b.image.Bounds().Dx() / 2

	if y >= float64(screenHeight-radius) || y <= float64(radius) {
		b.y = max(0, min(float64(screenHeight-radius), y))
		b.dy *= -1
	} else {
		b.y += b.dy
	}
	if x >= float64(screenWidth-radius) {
		b.Reset(screenHeight, screenWidth)
		return 1
	} else if x <= float64(radius) {
		b.Reset(screenHeight, screenWidth)
		return -1
	} else {
		b.x += b.dx
		return 0
	}
}
