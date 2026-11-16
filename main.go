package pong

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"image/color"
	"log"
	"math"
	"unicode"

	"github.com/hajimehoshi/ebiten/examples/resources/fonts"
	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/ebitenutil"
	"github.com/hajimehoshi/ebiten/v2/inpututil"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

type mode int

const (
	modeMenu mode = iota
	modeJoin
	modeConnecting
	modeHostWait
	modePlaying
	modeGameOver
)

type Game struct {
	p1, p2 *Player
	ball   *Ball

	scoreFace *text.GoTextFace
	menuFace  *text.GoTextFace

	mode      mode
	net       *netConn
	role      string // "host" (P1, authoritative) or "guest" (P2)
	quick     bool   // waiting for a quickmatch opponent (no room code)
	local2P   bool   // both paddles on this keyboard
	room      string
	joinInput string
	status    string
	winner    int
	ticks     int

	connCh chan connResult
}

type connResult struct {
	conn *netConn
	role string
	room string
	err  error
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
	// these can be changed freely without touching gameplay. Mobile builds
	// ignore them (the view is the whole screen).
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

func (g *Game) resetMatch() {
	g.winner = 0
	g.p1.score, g.p2.score = 0, 0
	paddleH := float64(g.p1.image.Bounds().Dy())
	g.p1.y = (screenHeight - paddleH) / 2
	g.p2.y = (screenHeight - paddleH) / 2
	g.ball.Reset(screenHeight, screenWidth)
}

func (g *Game) startConnect(room string, create, quick bool) {
	g.mode = modeConnecting
	g.status = "Connecting…"
	g.local2P = false
	g.quick = quick
	g.role = ""
	g.room = ""
	go func() {
		conn, role, roomCode, err := connect(room, create, quick)
		g.connCh <- connResult{conn, role, roomCode, err}
	}()
}

func (g *Game) leaveToMenu(msg string) {
	if g.net != nil {
		g.net.close()
		g.net = nil
	}
	g.local2P = false
	g.quick = false
	g.role = ""
	g.resetMatch()
	g.status = msg
	g.mode = modeMenu
}

// setupHostControls makes P1 the local player (arrow keys) and P2 remote.
func (g *Game) setupHostControls() {
	g.p1.up, g.p1.down = ebiten.KeyArrowUp, ebiten.KeyArrowDown
	g.p2.remote = true
}

// setupGuestControls makes P2 the local player (arrow keys); everything
// else is rendered from host state. The guest is authoritative over its
// own paddle, so it never waits a round trip to see it move.
func (g *Game) setupGuestControls() {
	g.p2.up, g.p2.down = ebiten.KeyArrowUp, ebiten.KeyArrowDown
	g.p2.remote = false
}

func (g *Game) Update() error {
	g.ticks++

	// Asynchronous connect handshake finished?
	select {
	case r := <-g.connCh:
		if r.err == nil && g.mode != modeConnecting {
			r.conn.close() // user pressed Esc meanwhile
		} else if r.err != nil {
			g.status = r.err.Error()
			g.mode = modeMenu
		} else {
			g.net = r.conn
			g.role = r.role
			g.room = r.room
			g.status = ""
			if r.role == "host" {
				g.setupHostControls()
				g.mode = modeHostWait
			} else {
				g.setupGuestControls()
				g.resetMatch()
				g.mode = modePlaying
			}
		}
	default:
	}

	// Connection dropped?
	if g.net != nil {
		select {
		case reason := <-g.net.closed:
			g.leaveToMenu("Disconnected: " + reason)
			return nil
		default:
		}
	}

	g.pumpNet()

	switch g.mode {
	case modeMenu:
		if g.taps(g.menuButtons()) {
			break
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyH) {
			g.startConnect("", true, false)
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyJ) {
			g.joinInput = ""
			g.mode = modeJoin
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyK) {
			g.startConnect("", false, true)
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyL) {
			g.startLocal2P()
		}

	case modeJoin:
		if g.taps(g.joinButtons()) {
			break
		}
		for _, r := range ebiten.AppendInputChars(nil) {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				g.typeJoinChar(string(unicode.ToUpper(r)))
			}
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyBackspace) {
			g.backspaceJoin()
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyEnter) {
			g.confirmJoin()
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyEscape) {
			g.mode = modeMenu
		}

	case modeConnecting:
		if g.taps(g.cancelButtons(func() {
			g.status = "Canceled"
			g.mode = modeMenu
		})) {
			break
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyEscape) {
			g.status = "Canceled"
			g.mode = modeMenu
		}

	case modeHostWait:
		if g.taps(g.cancelButtons(func() { g.leaveToMenu("Canceled") })) {
			break
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyEscape) {
			g.leaveToMenu("Canceled")
		}

	case modePlaying:
		if g.taps(g.menuButtonButtons()) {
			return nil
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyEscape) {
			g.leaveToMenu("Left the game")
			return nil
		}
		g.trackTouch()
		switch {
		case g.local2P, g.role == "host":
			g.updatePhysics()
			if g.net != nil {
				g.net.sendGame(marshalMsg(g.snapshot()))
			}
			if g.winner != 0 {
				g.mode = modeGameOver
				if g.net != nil {
					g.net.send(marshalMsg(endMsg{Type: msgEnd, Winner: g.winner}))
				}
			}
		case g.role == "guest":
			g.updateGuest()
		}

	case modeGameOver:
		if g.taps(g.gameOverButtons()) {
			break
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyEscape) {
			g.leaveToMenu("Left the game")
			return nil
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyR) {
			g.requestRematch()
		}
	}

	return nil
}

// pumpNet applies all pending messages from the data channels.
// Control messages are reliable/ordered ("ctrl"); state and input travel
// on the unreliable/unordered "game" channel.
func (g *Game) pumpNet() {
	if g.net == nil {
		return
	}
	for _, raw := range g.net.recvGame() {
		switch typeOf(raw) {
		case msgState:
			if g.role == "guest" && g.mode == modePlaying {
				var s stateMsg
				if json.Unmarshal([]byte(raw), &s) == nil {
					g.ball.x, g.ball.y = s.BX, s.BY
					g.p1.y = s.P1
					g.p1.score, g.p2.score = s.S1, s.S2
				}
			}
		case msgInput:
			if g.role == "host" {
				var in inputMsg
				if json.Unmarshal([]byte(raw), &in) == nil {
					g.p2.y = in.Y
				}
			}
		}
	}
	for _, raw := range g.net.recv() {
		switch typeOf(raw) {
		case msgPeerJoined:
			if g.role == "host" && g.mode == modeHostWait {
				g.resetMatch()
				g.mode = modePlaying
				g.net.send(marshalMsg(simpleMsg{Type: msgStart}))
			}
		case msgPeerLeft:
			g.leaveToMenu("Opponent left")
			return
		case msgStart:
			if g.role == "guest" {
				g.status = ""
				g.resetMatch()
				g.mode = modePlaying
			}
		case msgEnd:
			if g.role == "guest" {
				var e endMsg
				if json.Unmarshal([]byte(raw), &e) == nil {
					g.winner = e.Winner
					g.mode = modeGameOver
				}
			}
		case msgRematch:
			if g.role == "host" && g.mode == modeGameOver {
				g.resetMatch()
				g.mode = modePlaying
				g.net.send(marshalMsg(simpleMsg{Type: msgStart}))
			}
		}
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
		g.winner = 1
	}
	if g.p2.score >= winScore {
		g.winner = 2
	}
}

// updateGuest moves the local paddle (P2) immediately and streams its
// position to the host. Dropped packets are harmless: the next frame
// carries the current position again.
func (g *Game) updateGuest() {
	g.p2.Move()
	g.net.sendGame(marshalMsg(inputMsg{Type: msgInput, Y: g.p2.y}))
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
	if g.status != "" {
		g.drawCentered(screen, g.status, 540, g.menuFace)
	}
}

func (g *Game) Draw(screen *ebiten.Image) {
	switch g.mode {
	case modeMenu:
		g.drawCentered(screen, "P O N G", 110, g.scoreFace)
		g.drawButtons(screen, g.menuButtons())
		g.drawCentered(screen, fmt.Sprintf("First to %d wins", winScore), 500, g.menuFace)
		g.drawStatus(screen)

	case modeJoin:
		g.drawCentered(screen, "Enter room code:", 85, g.menuFace)
		cursor := ""
		if g.ticks/30%2 == 0 {
			cursor = "_"
		}
		g.drawCentered(screen, g.joinInput+cursor, 128, g.scoreFace)
		g.drawButtons(screen, g.joinButtons())
		g.drawCentered(screen, "[Enter] Join   [Esc] Back", 545, g.menuFace)

	case modeConnecting:
		g.drawCentered(screen, "Connecting…", 240, g.menuFace)
		g.drawButtons(screen, g.cancelButtons(func() {
			g.status = "Canceled"
			g.mode = modeMenu
		}))

	case modeHostWait:
		if g.quick {
			g.drawCentered(screen, "Quick match", 200, g.menuFace)
			g.drawCentered(screen, "Searching for opponent…", 270, g.menuFace)
		} else {
			g.drawCentered(screen, "Room code:", 190, g.menuFace)
			g.drawCentered(screen, g.room, 240, g.scoreFace)
			g.drawCentered(screen, "Waiting for opponent…", 320, g.menuFace)
		}
		g.drawButtons(screen, g.cancelButtons(func() { g.leaveToMenu("Canceled") }))

	case modePlaying, modeGameOver:
		g.drawGame(screen)
		if g.mode == modeGameOver {
			g.drawCentered(screen, fmt.Sprintf("Player %d wins!", g.winner), 250, g.scoreFace)
			g.drawButtons(screen, g.gameOverButtons())
			g.drawStatus(screen)
			break
		}
		g.drawButtons(screen, g.menuButtonButtons())
	}
}

// drawButtons renders tappable controls: a filled rectangle, a border, and a
// centered label. The same rectangles are hit-tested in Update.
func (g *Game) drawButtons(screen *ebiten.Image, buttons []button) {
	fill := color.RGBA{38, 38, 46, 255}
	border := color.RGBA{190, 190, 200, 255}
	for _, b := range buttons {
		x, y := float32(b.rect.Min.X), float32(b.rect.Min.Y)
		w, h := float32(b.rect.Dx()), float32(b.rect.Dy())
		vector.FillRect(screen, x, y, w, h, fill, false)
		vector.StrokeRect(screen, x, y, w, h, 2, border, false)

		tw, th := text.Measure(b.label, g.menuFace, 0)
		op := &text.DrawOptions{}
		op.GeoM.Translate(float64(x)+(float64(w)-tw)/2, float64(y)+(float64(h)-th)/2)
		op.ColorScale.ScaleWithColor(color.White)
		text.Draw(screen, b.label, g.menuFace, op)
	}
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
// desktop/wasm entry point (cmd/pong) and the mobile binding (mobile).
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
		connCh:    make(chan connResult, 1),
	}
}
