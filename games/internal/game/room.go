package game

import (
	"encoding/json"
	"fmt"
	"unicode"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/inpututil"
	"github.com/henzmiguel/games/games/internal/pong"
	"github.com/henzmiguel/games/games/internal/signaling"
)

// mode is the screen/state the room is currently showing.
type mode int

const (
	modeMenu mode = iota
	modeJoin
	modeConnecting
	modeHostWait
	modePlaying
	modeGameOver
)

// room is the lobby around a match: it owns the current screen, the
// network connection and the role the local player has in it. A room is
// always embedded in a Game because starting and leaving a match needs
// the paddles and the ball.
type room struct {
	mode      mode
	net       *netConn
	role      string // "host" (P1, authoritative) or "guest" (P2)
	quick     bool   // waiting for a quickmatch opponent (no room code)
	bot       *botMatch
	code      string
	joinInput string
	status    string
	winner    int
	ticks     int

	connID uint64
	connCh chan connResult
}

type connResult struct {
	id   uint64
	conn *netConn
	role string
	room string
	err  error
}

// The game is keyboard-driven, so each screen prints the keys that drive it.
// Menu entries sit on the same row grid the menu always used.
const (
	menuRowY          = 172
	menuRowPitch      = 60
	menuRowTextOffset = 14 // centers a label vertically in its row
	cancelRowY        = menuRowY + 3*menuRowPitch
	cancelHint        = "[Esc] Cancel"
	screenMargin      = 10
)

// menuItems are the main-menu rows, in the order of their keys.
var menuItems = []string{
	"[H] Host a game",
	"[J] Join a game",
	"[K] Quick match",
	"[L] Local 2 players",
	"[B] Play training bot",
}

// resetMatch clears the score and recenters the paddles and the ball.
func (r *room) resetMatch(g *Game) {
	r.winner = 0
	g.match.Reset()
}

func (r *room) startConnect(code string, create, quick bool, bot *botMatch) {
	r.bot = bot
	r.mode = modeConnecting
	r.status = "Connecting…"
	r.quick = quick
	r.role = ""
	r.code = ""
	r.connID++
	id := r.connID
	request := signaling.OfferRequest{Room: code, Create: create, Quick: quick}
	if bot != nil {
		request.Training = "player"
	}
	go func() {
		conn, role, roomCode, err := connect(request)
		r.connCh <- connResult{id: id, conn: conn, role: role, room: roomCode, err: err}
	}()
}

func (r *room) leave(g *Game, msg string) {
	if r.net != nil {
		r.net.close()
		r.net = nil
	}
	r.quick = false
	r.role = ""
	r.bot = nil
	r.resetMatch(g)
	r.status = msg
	r.mode = modeMenu
}

// setupHostControls makes P1 the local player (arrow keys) and P2 remote.
func (r *room) setupHostControls(g *Game) {
	g.p1.up, g.p1.down = ebiten.KeyArrowUp, ebiten.KeyArrowDown
	g.p2.remote = true
}

// setupGuestControls makes P2 the local player (arrow keys); everything
// else is rendered from host state. The guest is authoritative over its
// own paddle, so it never waits a round trip to see it move.
func (r *room) setupGuestControls(g *Game) {
	g.p2.up, g.p2.down = ebiten.KeyArrowUp, ebiten.KeyArrowDown
	g.p2.remote = false
}

// update advances the room one frame: first the connection lifecycle,
// then the screen the room is currently on. While a match is in progress
// it hands the frame over to the game.
func (r *room) update(g *Game) {
	r.ticks++

	// Asynchronous connect handshake finished?
	select {
	case res := <-r.connCh:
		if res.id != r.connID || r.mode != modeConnecting {
			if res.conn != nil {
				res.conn.close()
			}
		} else if res.err != nil {
			r.status = res.err.Error()
			r.mode = modeMenu
		} else {
			r.net = res.conn
			r.role = res.role
			r.code = res.room
			r.status = ""
			if res.role == "host" {
				r.setupHostControls(g)
				r.mode = modeHostWait
			} else {
				r.setupGuestControls(g)
				r.resetMatch(g)
				r.mode = modePlaying
			}
		}
	default:
	}

	// Connection dropped?
	if r.net != nil {
		select {
		case reason := <-r.net.closed:
			r.leave(g, "Disconnected: "+reason)
			return
		default:
		}
	}

	r.pumpNet(g)

	switch r.mode {
	case modeMenu:
		if inpututil.IsKeyJustPressed(ebiten.KeyH) {
			r.startConnect("", true, false, nil)
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyJ) {
			r.joinInput = ""
			r.mode = modeJoin
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyK) {
			r.startConnect("", false, true, nil)
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyL) {
			r.startLocal2P(g)
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyB) {
			r.startConnect("", false, false, &botMatch{session: pong.NewTrainingSession(&g.match)})
		}

	case modeJoin:
		for _, ch := range ebiten.AppendInputChars(nil) {
			if unicode.IsLetter(ch) || unicode.IsDigit(ch) {
				r.typeJoinChar(string(unicode.ToUpper(ch)))
			}
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyBackspace) {
			r.backspaceJoin()
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyEnter) {
			r.confirmJoin(g)
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyEscape) {
			r.mode = modeMenu
		}

	case modeConnecting:
		if inpututil.IsKeyJustPressed(ebiten.KeyEscape) {
			r.status = "Canceled"
			r.mode = modeMenu
		}

	case modeHostWait:
		if inpututil.IsKeyJustPressed(ebiten.KeyEscape) {
			r.leave(g, "Canceled")
		}

	case modePlaying:
		if inpututil.IsKeyJustPressed(ebiten.KeyEscape) {
			r.leave(g, "Left the game")
			return
		}
		if r.bot == nil {
			g.updateMatch()
		}

	case modeGameOver:
		if inpututil.IsKeyJustPressed(ebiten.KeyEscape) {
			r.leave(g, "Left the game")
			return
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyR) {
			r.requestRematch(g)
		}
	}
}

// pumpNet applies all pending messages from the data channels.
// Control messages are reliable/ordered ("ctrl"); state and input travel
// on the unreliable/unordered "game" channel.
func (r *room) pumpNet(g *Game) {
	if r.net == nil {
		return
	}
	if r.bot != nil {
		r.net.recvGame()
		r.updateBot(g)
		return
	}
	for _, raw := range r.net.recvGame() {
		switch typeOf(raw) {
		case msgState:
			if r.role == "guest" && r.mode == modePlaying {
				var s stateMsg
				if json.Unmarshal([]byte(raw), &s) == nil {
					g.match.Ball.X, g.match.Ball.Y = s.BX, s.BY
					g.match.Left.Y = s.P1
					g.match.Left.Score, g.match.Right.Score = s.S1, s.S2
				}
			}
		case msgInput:
			if r.role == "host" {
				var in inputMsg
				if json.Unmarshal([]byte(raw), &in) == nil {
					g.match.Right.Y = in.Y
				}
			}
		}
	}
	for _, raw := range r.net.recv() {
		switch typeOf(raw) {
		case msgPeerJoined:
			if r.role == "host" && r.mode == modeHostWait {
				r.resetMatch(g)
				r.mode = modePlaying
				r.net.send(marshalMsg(simpleMsg{Type: msgStart}))
			}
		case msgPeerLeft:
			r.leave(g, "Opponent left")
			return
		case msgStart:
			if r.role == "guest" {
				r.status = ""
				r.resetMatch(g)
				r.mode = modePlaying
			}
		case msgEnd:
			if r.role == "guest" {
				var e endMsg
				if json.Unmarshal([]byte(raw), &e) == nil {
					r.winner = e.Winner
					r.mode = modeGameOver
				}
			}
		case msgRematch:
			if r.role == "host" && r.mode == modeGameOver {
				r.resetMatch(g)
				r.mode = modePlaying
				r.net.send(marshalMsg(simpleMsg{Type: msgStart}))
			}
		}
	}
}

// draw renders the lobby screens owned by the room: the menu, the room-code
// entry, connecting and waiting for an opponent.
func (r *room) draw(g *Game, screen *ebiten.Image) {
	switch r.mode {
	case modeMenu:
		g.drawCentered(screen, "P O N G", 110, g.scoreFace)
		for i, item := range menuItems {
			g.drawCentered(screen, item, float64(menuRowY+i*menuRowPitch+menuRowTextOffset), g.menuFace)
		}
		g.drawCentered(screen, fmt.Sprintf("First to %d wins", pong.WinScore), 500, g.menuFace)
		g.drawStatus(screen)

	case modeJoin:
		g.drawCentered(screen, "Enter room code:", 85, g.menuFace)
		cursor := ""
		if r.ticks/30%2 == 0 {
			cursor = "_"
		}
		g.drawCentered(screen, r.joinInput+cursor, 128, g.scoreFace)
		g.drawCentered(screen, "[Enter] Join   [Esc] Back", 545, g.menuFace)

	case modeConnecting:
		g.drawCentered(screen, "Connecting…", 240, g.menuFace)
		g.drawCentered(screen, cancelHint, cancelRowY, g.menuFace)

	case modeHostWait:
		if r.bot != nil {
			g.drawCentered(screen, "Waiting for training bot…", 270, g.menuFace)
		} else if r.quick {
			g.drawCentered(screen, "Quick match", 200, g.menuFace)
			g.drawCentered(screen, "Searching for opponent…", 270, g.menuFace)
		} else {
			g.drawCentered(screen, "Room code:", 190, g.menuFace)
			g.drawCentered(screen, r.code, 240, g.scoreFace)
			g.drawCentered(screen, "Waiting for opponent…", 320, g.menuFace)
		}
		g.drawCentered(screen, cancelHint, cancelRowY, g.menuFace)
	}
}

// startLocal2P starts a shared-keyboard match: P1 on A/D, P2 on the arrows.
func (r *room) startLocal2P(g *Game) {
	r.bot = nil
	r.role = "host"
	g.p1.up, g.p1.down = ebiten.KeyA, ebiten.KeyD
	g.p2.up, g.p2.down = ebiten.KeyArrowLeft, ebiten.KeyArrowRight
	g.p2.remote = false
	r.resetMatch(g)
	r.mode = modePlaying
}

// typeJoinChar appends a character typed into the room-code field.
func (r *room) typeJoinChar(ch string) {
	if len(r.joinInput) < 4 {
		r.joinInput += ch
	}
}

// backspaceJoin removes the last character typed.
func (r *room) backspaceJoin() {
	if len(r.joinInput) > 0 {
		r.joinInput = r.joinInput[:len(r.joinInput)-1]
	}
}

// confirmJoin connects if the code is complete.
func (r *room) confirmJoin(g *Game) {
	if len(r.joinInput) == 4 {
		r.startConnect(r.joinInput, false, false, nil)
	}
}

// requestRematch asks for a new match: hosts restart immediately, guests ask
// the host.
func (r *room) requestRematch(g *Game) {
	switch {
	case r.bot != nil:
		r.rematchBot()
	case r.role == "host":
		r.resetMatch(g)
		r.mode = modePlaying
		if r.net != nil {
			r.net.send(marshalMsg(simpleMsg{Type: msgStart}))
		}
	case r.role == "guest" && r.net != nil:
		if r.net.send(marshalMsg(simpleMsg{Type: msgRematch})) {
			r.status = "Rematch requested…"
		}
	}
}
