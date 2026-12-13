package pong

import (
	"math"
	"math/rand/v2"
)

const (
	Width         = 800
	Height        = 600
	PaddleWidth   = 10
	PaddleHeight  = 100
	PaddleOffset  = 20
	BallRadius    = 10
	WinScore      = 3
	MaxMultiplier = 3.0
	paddleSpeed   = 5.0
	acceleration  = 1.2
)

type Action int

const (
	Stay Action = iota
	Up
	Down
	KeepPosition // The network peer supplies its own paddle position.
)

type Paddle struct {
	X, Y       float64
	Score      int
	lastAction Action
	multiplier float64
}

// Motion encodes the last direction and acceleration in a single signed value.
func (p *Paddle) Motion() float64 {
	switch p.lastAction {
	case Up:
		return -p.multiplier
	case Down:
		return p.multiplier
	default:
		return 0
	}
}

func (p *Paddle) Move(action Action) {
	switch action {
	case Up, Down:
		if action == p.lastAction {
			p.multiplier = min(p.multiplier+acceleration, MaxMultiplier)
		} else {
			p.multiplier = 1
		}
		p.lastAction = action
		p.Y += paddleSpeed * p.Motion()
	case Stay:
		p.lastAction = Stay
		p.multiplier = 1
	}
	p.Y = max(0, min(p.Y, Height-PaddleHeight))
}

type Ball struct {
	X, Y, DX, DY float64
}

type Match struct {
	Left, Right Paddle
	Ball        Ball
	Winner      int
	rng         *rand.Rand
	serveSide   float64 // zero keeps serves directed toward the right paddle
}

func (m *Match) Seed(seed uint64) {
	m.rng = rand.New(rand.NewPCG(seed, 0))
	if m.serveSide != 0 {
		m.serveSide = 1 - 2*float64(seed%2)
	}
}

// SetAlternatingServes balances incoming serves during headless self-play.
func (m *Match) SetAlternatingServes(enabled bool) {
	if enabled {
		if m.serveSide == 0 {
			m.serveSide = 1
		}
	} else {
		m.serveSide = 0
	}
}

func (m *Match) Reset() {
	m.Left = Paddle{X: PaddleOffset, Y: (Height - PaddleHeight) / 2}
	m.Right = Paddle{X: Width - PaddleOffset - PaddleWidth, Y: (Height - PaddleHeight) / 2}
	m.Winner = 0
	m.serve()
}

func (m *Match) serve() {
	random := rand.Float64
	if m.rng != nil {
		random = m.rng.Float64
	}
	m.Ball = Ball{X: Width / 2, Y: Height / 2, DX: 5 + 2*random(), DY: 5 + 2*random()}
	if m.serveSide != 0 {
		m.Ball.DX *= m.serveSide
		m.serveSide *= -1
	}
}

func (m *Match) Step(left, right Action) {
	if m.Winner != 0 {
		return
	}

	b := &m.Ball
	x, y := b.X+b.DX, b.Y+b.DY
	if y >= Height-BallRadius || y <= BallRadius {
		b.Y = max(0, min(Height-BallRadius, y))
		b.DY *= -1
	} else {
		b.Y = y
	}
	switch {
	case x >= Width-BallRadius:
		m.Left.Score++
		m.serve()
	case x <= BallRadius:
		m.Right.Score++
		m.serve()
	default:
		b.X = x
	}

	collide(b, &m.Left)
	collide(b, &m.Right)
	m.Left.Move(left)
	m.Right.Move(right)

	switch {
	case m.Left.Score >= WinScore:
		m.Winner = 1
	case m.Right.Score >= WinScore:
		m.Winner = 2
	}
}

func collide(b *Ball, p *Paddle) {
	face := p.X + PaddleWidth
	direction := 1.0
	if b.DX > 0 {
		face = p.X
		direction = -1
	}
	if math.Abs(b.X-face) > BallRadius || b.Y+BallRadius < p.Y || b.Y-BallRadius > p.Y+PaddleHeight {
		return
	}

	offset := (b.Y - (p.Y + PaddleHeight/2)) / (PaddleHeight / 2)
	angle := max(-1.0, min(1.0, offset)) * math.Pi / 3
	speed := math.Hypot(b.DX, b.DY)
	b.DX = direction * speed * math.Cos(angle)
	b.DY = speed * math.Sin(angle)
	b.X = face + direction*BallRadius
}
