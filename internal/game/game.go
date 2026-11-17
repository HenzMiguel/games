package game

import (
	"bytes"
	"embed"
	"fmt"
	"image/color"
	"log"
	"math"

	"github.com/hajimehoshi/ebiten/examples/resources/fonts"
	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/ebitenutil"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

// Game owns the match itself: the two paddles and the ball. Everything
// around the match — menu screens, room codes, the connection handshake
// and the state machine that moves between them — lives in its room
// (see room.go).
type Game struct {
	p1, p2 *Player
	ball   *Ball

	scoreFace *text.GoTextFace
	menuFace  *text.GoTextFace

	room room
}

const (
	paddleSpeed   = 5.0
	acceleration  = 1.2
	maxMultiplier = 3.0
	// screenWidth/screenHeight are the logical resolution the game draws
	// in. Everything in the game (paddle positions, scoring, Layout) is
	// expressed in these units, so changing them changes gameplay.
	screenWidth  = 800
	screenHeight = 600

	// WindowWidth/WindowHeight are the desktop window size. The game is
	// still rendered at screenWidth x screenHeight and scaled to fit, so
	// these can be changed freely without touching gameplay.
	WindowWidth  = 1200
	WindowHeight = 900

	paddleOffset = 20

	dashWidth  = 4
	dashHeight = 12
	dashGap    = 12
)

func collision(b *Ball, p *Player) {
	radius := float64(b.image.Bounds().Dx()) / 2
	width := float64(p.image.Bounds().Dx())
	height := float64(p.image.Bounds().Dy())

	top := p.y
	bottom := p.y + height

	// p.x is the paddle's left edge, so the collision face depends on
	// the travel direction: a ball moving left hits the right face.
	face := p.x
	direction := 1.0
	if b.dx > 0 {
		direction = -1
	} else {
		face = p.x + width
	}

	horizontal := math.Abs(b.x-face) <= radius
	vertical := b.y+radius >= top && b.y-radius <= bottom

	if !horizontal || !vertical {
		return
	}

	// Calculate impact position.
	paddleCenter := top + height/2
	offset := b.y - paddleCenter
	normalized := max(-1.0, min(1.0, offset/(height/2))) // Place in the paddle that the ball touched

	// Choose ball speed and maximum bounce angle.
	speed := math.Hypot(b.dx, b.dy)
	maxAngle := math.Pi / 3 // 60 degrees

	angle := normalized * maxAngle

	b.dx = direction * speed * math.Cos(angle)
	b.dy = speed * math.Sin(angle)

	// Push the ball outside the collision face.
	b.x = face + direction*radius
}

func (g *Game) Update() error {
	g.room.update(g)
	return nil
}

// updateMatch advances one frame of a match. Hosts and shared-keyboard
// games simulate the physics and broadcast state; guests only stream their
// own paddle and let the host's snapshots drive everything else.
func (g *Game) updateMatch() {
	switch {
	case g.room.local2P, g.room.role == "host":
		g.updatePhysics()
		if g.room.net != nil {
			g.room.net.sendGame(marshalMsg(g.snapshot()))
		}
		if g.room.winner != 0 {
			g.room.mode = modeGameOver
			if g.room.net != nil {
				g.room.net.send(marshalMsg(endMsg{Type: msgEnd, Winner: g.room.winner}))
			}
		}
	case g.room.role == "guest":
		g.updateGuest()
	}
}

func (g *Game) updatePhysics() {
	point := g.ball.CheckPosition(screenHeight, screenWidth)

	if point < 0 {
		g.p1.score += point * -1
	}
	if point > 0 {
		g.p2.score += point
	}

	collision(g.ball, g.p1)
	collision(g.ball, g.p2)

	g.p1.Move()
	g.p2.Move()

	if g.p1.score >= winScore {
		g.room.winner = 1
	}
	if g.p2.score >= winScore {
		g.room.winner = 2
	}
}

// updateGuest moves the local paddle (P2) immediately and streams its
// position to the host. Dropped packets are harmless: the next frame
// carries the current position again.
func (g *Game) updateGuest() {
	g.p2.Move()
	g.room.net.sendGame(marshalMsg(inputMsg{Type: msgInput, Y: g.p2.y}))
}

func (g *Game) snapshot() stateMsg {
	return stateMsg{
		Type: msgState,
		BX:   g.ball.x,
		BY:   g.ball.y,
		P1:   g.p1.y,
		S1:   g.p1.score,
		S2:   g.p2.score,
	}
}

func (g *Game) drawCentered(screen *ebiten.Image, str string, y float64, face *text.GoTextFace) {
	w, _ := text.Measure(str, face, 0)
	op := &text.DrawOptions{}
	op.GeoM.Translate((float64(screen.Bounds().Dx())-w)/2, y)
	op.ColorScale.ScaleWithColor(color.White)
	text.Draw(screen, str, face, op)
}

func (g *Game) drawStatus(screen *ebiten.Image) {
	if g.room.status != "" {
		g.drawCentered(screen, g.room.status, 540, g.menuFace)
	}
}

func (g *Game) Draw(screen *ebiten.Image) {
	switch g.room.mode {
	case modePlaying, modeGameOver:
		g.drawMatch(screen)
	default:
		g.room.draw(g, screen)
	}
}

// drawMatch renders the field plus, once the match is over, the result.
func (g *Game) drawMatch(screen *ebiten.Image) {
	g.drawGame(screen)

	if g.room.mode == modeGameOver {
		g.drawCentered(screen, fmt.Sprintf("Player %d wins!", g.room.winner), 250, g.scoreFace)
		g.drawCentered(screen, "[R] Rematch", 330, g.menuFace)
		g.drawCentered(screen, "[Esc] Menu", 390, g.menuFace)
		g.drawStatus(screen)
		return
	}
	g.drawRight(screen, "[Esc] Menu", screenMargin, 14, g.menuFace)
}

// drawRight draws str with its right edge a margin away from the right edge of
// the screen, for hints that live in a corner.
func (g *Game) drawRight(screen *ebiten.Image, str string, margin, y float64, face *text.GoTextFace) {
	w, _ := text.Measure(str, face, 0)
	op := &text.DrawOptions{}
	op.GeoM.Translate(float64(screen.Bounds().Dx())-margin-w, y)
	op.ColorScale.ScaleWithColor(color.White)
	text.Draw(screen, str, face, op)
}

// drawDivider renders the center line: 25 dashes of 4×12 px with 12 px
// gaps, exactly covering the 600 px height.
func (g *Game) drawDivider(screen *ebiten.Image) {
	dashX := float32((screenWidth - dashWidth) / 2)
	gray := color.RGBA{128, 128, 128, 255}
	for y := 0; y < screenHeight; y += dashHeight + dashGap {
		vector.FillRect(screen, dashX, float32(y), dashWidth, dashHeight, gray, false)
	}
}

func (g *Game) drawGame(screen *ebiten.Image) {
	p1, p2 := g.p1, g.p2
	ball := g.ball.image

	g.drawDivider(screen)

	score := fmt.Sprintf("%d   %d", p1.score, p2.score)

	textWidth, _ := text.Measure(score, g.scoreFace, 0)

	op := &text.DrawOptions{}

	// Center horizontally.
	x := (float64(screen.Bounds().Dx()) - textWidth) / 2
	op.GeoM.Translate(x, 20)

	// White text.
	op.ColorScale.ScaleWithColor(color.White)

	text.Draw(screen, score, g.scoreFace, op)

	op1 := &ebiten.DrawImageOptions{}
	op1.GeoM.Translate(p1.x, p1.y)
	screen.DrawImage(p1.image, op1)

	op2 := &ebiten.DrawImageOptions{}
	op2.GeoM.Translate(p2.x, p2.y)
	screen.DrawImage(p2.image, op2)

	radius := float64(g.ball.image.Bounds().Dx()) / 2
	op3 := &ebiten.DrawImageOptions{}
	op3.GeoM.Translate(g.ball.x-radius, g.ball.y-radius)
	screen.DrawImage(ball, op3)
}

func (g *Game) Layout(outsideWidth, outsideHeight int) (int, int) {
	return screenWidth, screenHeight
}

//go:embed assets/bar.png assets/ball.png
var assets embed.FS

func loadImage(path string) *ebiten.Image {
	f, err := assets.Open(path)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()

	img, _, err := ebitenutil.NewImageFromReader(f)
	if err != nil {
		log.Fatal(err)
	}
	return img
}

// New builds a game with its sprites and fonts loaded. It is shared by the
// desktop and wasm entry point (cmd/pong).
func New() *Game {
	p1 := loadImage("assets/bar.png")
	p2 := loadImage("assets/bar.png")
	ball := loadImage("assets/ball.png")

	paddleW := float64(p1.Bounds().Dx())

	s, _ := text.NewGoTextFaceSource(bytes.NewReader(fonts.MPlus1pRegular_ttf))

	return &Game{
		p1:        InitPlayer(p1, ebiten.KeyArrowUp, ebiten.KeyArrowDown, paddleOffset),
		p2:        InitPlayer(p2, ebiten.KeyArrowLeft, ebiten.KeyArrowRight, screenWidth-paddleOffset-paddleW),
		ball:      InitBall(ball, screenHeight, screenWidth),
		scoreFace: &text.GoTextFace{Source: s, Size: 64},
		menuFace:  &text.GoTextFace{Source: s, Size: 36},
		room:      room{connCh: make(chan connResult, 1)},
	}
}
