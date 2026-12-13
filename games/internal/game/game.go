package game

import (
	"bytes"
	"embed"
	"fmt"
	"image/color"
	"log"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/ebitenutil"
	"github.com/hajimehoshi/ebiten/v2/examples/resources/fonts"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
	"github.com/henzmiguel/games/games/internal/pong"
)

// Game owns the match itself: the two paddles and the ball. Everything
// around the match — menu screens, room codes, the connection handshake
// and the state machine that moves between them — lives in its room
// (see room.go).
type Game struct {
	match        pong.Match
	p1, p2       playerControls
	paddle, ball *ebiten.Image

	scoreFace *text.GoTextFace
	menuFace  *text.GoTextFace

	room room
}

const (
	// screenWidth/screenHeight are the logical resolution the game draws
	// in. Everything in the game (paddle positions, scoring, Layout) is
	// expressed in these units, so changing them changes gameplay.
	screenWidth  = pong.Width
	screenHeight = pong.Height

	// WindowWidth/WindowHeight are the desktop window size. The game is
	// still rendered at screenWidth x screenHeight and scaled to fit, so
	// these can be changed freely without touching gameplay.
	WindowWidth  = 1200
	WindowHeight = 900

	dashWidth  = 4
	dashHeight = 12
	dashGap    = 12
)

func (g *Game) Update() error {
	g.room.update(g)
	return nil
}

// updateMatch advances one frame of a match. Hosts and shared-keyboard
// games simulate the physics and broadcast state; guests only stream their
// own paddle and let the host's snapshots drive everything else.
func (g *Game) updateMatch() {
	switch {
	case g.room.role == "host":
		g.match.Step(g.p1.action(), g.p2.action())
		g.room.winner = g.match.Winner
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

// updateGuest moves the local paddle (P2) immediately and streams its
// position to the host. Dropped packets are harmless: the next frame
// carries the current position again.
func (g *Game) updateGuest() {
	g.match.Right.Move(g.p2.action())
	g.room.net.sendGame(marshalMsg(inputMsg{Type: msgInput, Y: g.match.Right.Y}))
}

func (g *Game) snapshot() stateMsg {
	return stateMsg{
		Type: msgState,
		BX:   g.match.Ball.X,
		BY:   g.match.Ball.Y,
		P1:   g.match.Left.Y,
		S1:   g.match.Left.Score,
		S2:   g.match.Right.Score,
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
		result := "Round ended"
		if g.room.winner != 0 {
			result = fmt.Sprintf("Player %d wins!", g.room.winner)
		}
		g.drawCentered(screen, result, 250, g.scoreFace)
		g.drawCentered(screen, "[R] Rematch", 330, g.menuFace)
		g.drawCentered(screen, "[Esc] Menu", 390, g.menuFace)
		g.drawStatus(screen)
		return
	}
	g.drawRight(screen, "[Esc] Menu", screenMargin, 14, g.menuFace)
	if g.room.bot != nil {
		g.drawRight(screen, "[↑/↓] Move", screenMargin, 54, g.menuFace)
	}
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
	p1, p2 := g.match.Left, g.match.Right

	g.drawDivider(screen)

	score := fmt.Sprintf("%d   %d", p1.Score, p2.Score)
	g.drawCentered(screen, score, 20, g.scoreFace)

	op1 := &ebiten.DrawImageOptions{}
	op1.GeoM.Translate(p1.X, p1.Y)
	screen.DrawImage(g.paddle, op1)

	op2 := &ebiten.DrawImageOptions{}
	op2.GeoM.Translate(p2.X, p2.Y)
	screen.DrawImage(g.paddle, op2)

	radius := float64(pong.BallRadius)
	op3 := &ebiten.DrawImageOptions{}
	op3.GeoM.Translate(g.match.Ball.X-radius, g.match.Ball.Y-radius)
	screen.DrawImage(g.ball, op3)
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
	s, _ := text.NewGoTextFaceSource(bytes.NewReader(fonts.MPlus1pRegular_ttf))
	g := &Game{
		p1:        playerControls{up: ebiten.KeyArrowUp, down: ebiten.KeyArrowDown},
		p2:        playerControls{up: ebiten.KeyArrowLeft, down: ebiten.KeyArrowRight},
		paddle:    loadImage("assets/bar.png"),
		ball:      loadImage("assets/ball.png"),
		scoreFace: &text.GoTextFace{Source: s, Size: 64},
		menuFace:  &text.GoTextFace{Source: s, Size: 36},
		room:      room{connCh: make(chan connResult, 1)},
	}
	g.match.Reset()
	return g
}
