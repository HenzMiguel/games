package pong

// Touch UI. Every screen that can be driven by keys also exposes tappable
// buttons built from the same layout, so a phone can play the whole game
// without a keyboard. The mouse is treated as a pointer too, which keeps the
// touch path testable (and usable) on desktop.

import (
	"image"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/inpututil"
)

// point is a pointer position in logical (Layout) coordinates.
type point struct{ x, y float64 }

// heldPointers returns every pointer currently down: fingers on a touch
// screen plus the left mouse button.
func heldPointers() []point {
	var out []point
	for _, id := range ebiten.AppendTouchIDs(nil) {
		x, y := ebiten.TouchPositionF(id)
		out = append(out, point{x, y})
	}
	if ebiten.IsMouseButtonPressed(ebiten.MouseButtonLeft) {
		x, y := ebiten.CursorPositionF()
		out = append(out, point{x, y})
	}
	return out
}

// pressedPointers returns the pointers that went down during this tick.
func pressedPointers() []point {
	var out []point
	for _, id := range inpututil.AppendJustPressedTouchIDs(nil) {
		x, y := ebiten.TouchPositionF(id)
		out = append(out, point{x, y})
	}
	if inpututil.IsMouseButtonJustPressed(ebiten.MouseButtonLeft) {
		x, y := ebiten.CursorPositionF()
		out = append(out, point{x, y})
	}
	return out
}

// button is a tappable rectangle. Update hit-tests the same list that Draw
// renders, so a button cannot be drawn where it cannot be tapped.
type button struct {
	label  string
	rect   image.Rectangle
	action func()
}

// tapped reports whether any of the given pointer presses landed on the
// button.
func (b button) tapped(presses []point) bool {
	for _, p := range presses {
		if float64(b.rect.Min.X) <= p.x && p.x < float64(b.rect.Max.X) &&
			float64(b.rect.Min.Y) <= p.y && p.y < float64(b.rect.Max.Y) {
			return true
		}
	}
	return false
}

// handleButtons runs the action of the first tapped button and reports whether
// one was hit.
func handleButtons(buttons []button, presses []point) bool {
	for _, b := range buttons {
		if b.tapped(presses) {
			b.action()
			return true
		}
	}
	return false
}

// centeredRect returns a rectangle of the given size centered horizontally.
func centeredRect(y, width, height int) image.Rectangle {
	x := (screenWidth - width) / 2
	return image.Rect(x, y, x+width, y+height)
}

const (
	buttonWidth  = 360
	buttonHeight = 46
	buttonPitch  = 60
)

// menuButtons is the main menu: one row per mode.
func (g *Game) menuButtons() []button {
	rows := []button{
		{label: "[H] Host a game", action: func() { g.startConnect("", true, false) }},
		{label: "[J] Join a game", action: func() { g.joinInput = ""; g.mode = modeJoin }},
		{label: "[K] Quick match", action: func() { g.startConnect("", false, true) }},
		{label: "[L] Local 2 players", action: func() { g.startLocal2P() }},
	}
	for i := range rows {
		rows[i].rect = centeredRect(menuRowY+i*buttonPitch, buttonWidth, buttonHeight)
	}
	return rows
}

// menuRowY is the y of the first menu row.
const menuRowY = 200

// joinButtons is the on-screen keypad for room codes: the same alphabet the
// relay generates, plus delete and connect.
func (g *Game) joinButtons() []button {
	const (
		cols  = 8
		keyW  = 74
		keyH  = 50
		gap   = 8
		gridW = cols*keyW + (cols-1)*gap
	)
	x0 := (screenWidth - gridW) / 2
	y0 := 232

	var out []button
	for i, r := range roomAlphabet {
		col, row := i%cols, i/cols
		ch := string(r)
		out = append(out, button{
			label:  ch,
			rect:   image.Rect(x0+col*(keyW+gap), y0+row*(keyH+gap), x0+col*(keyW+gap)+keyW, y0+row*(keyH+gap)+keyH),
			action: func() { g.typeJoinChar(ch) },
		})
	}

	rowY := y0 + 4*(keyH+gap) + 10
	del := button{
		label:  "Del",
		rect:   image.Rect(screenWidth/2-130, rowY, screenWidth/2-10, rowY+keyH),
		action: func() { g.backspaceJoin() },
	}
	connect := button{
		label:  "Connect",
		rect:   image.Rect(screenWidth/2+10, rowY, screenWidth/2+210, rowY+keyH),
		action: func() { g.confirmJoin() },
	}
	return append(out, del, connect)
}

// roomAlphabet mirrors the relay's code alphabet (no ambiguous characters).
const roomAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// taps runs the action of the first tapped button and reports whether one was
// hit.
func (g *Game) taps(buttons []button) bool {
	return handleButtons(buttons, pressedPointers())
}

// cancelButtons is the single back control of a connecting/waiting screen.
func (g *Game) cancelButtons(action func()) []button {
	return []button{{
		label:  "[Esc] Cancel",
		rect:   centeredRect(menuRowY+3*buttonPitch, buttonWidth, buttonHeight),
		action: action,
	}}
}

// menuButtonButtons is the small control in the top-right corner while
// playing; it is the touch equivalent of Esc.
func (g *Game) menuButtonButtons() []button {
	return []button{{
		label:  "Menu",
		rect:   image.Rect(screenWidth-118, 8, screenWidth-10, 48),
		action: func() { g.leaveToMenu("Left the game") },
	}}
}

// gameOverButtons offers the same actions as R and Esc.
func (g *Game) gameOverButtons() []button {
	y := 320
	return []button{
		{label: "[R] Rematch", rect: centeredRect(y, 240, buttonHeight), action: g.requestRematch},
		{label: "[Esc] Menu", rect: centeredRect(y+buttonPitch, 240, buttonHeight), action: func() { g.leaveToMenu("Left the game") }},
	}
}

// startLocal2P starts a shared-keyboard match, and on a touch screen puts one
// paddle on each half of the screen.
func (g *Game) startLocal2P() {
	g.local2P = true
	g.role = "host"
	g.p1.up, g.p1.down = ebiten.KeyA, ebiten.KeyD
	g.p2.up, g.p2.down = ebiten.KeyArrowLeft, ebiten.KeyArrowRight
	g.p2.remote = false
	g.resetMatch()
	g.mode = modePlaying
}

// typeJoinChar appends a character entered on the keypad.
func (g *Game) typeJoinChar(ch string) {
	if len(g.joinInput) < 4 {
		g.joinInput += ch
	}
}

// backspaceJoin removes the last character entered.
func (g *Game) backspaceJoin() {
	if len(g.joinInput) > 0 {
		g.joinInput = g.joinInput[:len(g.joinInput)-1]
	}
}

// confirmJoin connects if the code is complete.
func (g *Game) confirmJoin() {
	if len(g.joinInput) == 4 {
		g.startConnect(g.joinInput, false, false)
	}
}

// requestRematch asks for a new match: hosts restart immediately, guests ask
// the host.
func (g *Game) requestRematch() {
	switch {
	case g.local2P, g.role == "host":
		g.resetMatch()
		g.mode = modePlaying
		if g.net != nil {
			g.net.send(marshalMsg(simpleMsg{Type: msgStart}))
		}
	case g.role == "guest" && g.net != nil:
		if g.net.send(marshalMsg(simpleMsg{Type: msgRematch})) {
			g.status = "Rematch requested…"
		}
	}
}

// trackTouch makes the local paddle(s) follow held pointers. In a network
// match only the player's own paddle moves; in local 2P the left half of the
// screen drives P1 and the right half drives P2.
func (g *Game) trackTouch() {
	held := heldPointers()
	if len(held) == 0 {
		return
	}
	switch {
	case g.local2P:
		for _, p := range held {
			if p.x < screenWidth/2 {
				g.p1.track(p.y)
			} else {
				g.p2.track(p.y)
			}
		}
	case g.role == "guest":
		g.p2.track(held[0].y)
	default:
		g.p1.track(held[0].y)
	}
}
