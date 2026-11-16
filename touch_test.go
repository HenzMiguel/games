package pong

// Tests for the touch UI's geometry and for the pieces of game state it
// manipulates. Everything here is pure: no Ebiten graphics, no game loop.

import (
	"image"
	"testing"
)

func TestButtonHitTest(t *testing.T) {
	b := button{label: "x", rect: image.Rect(100, 100, 200, 150)}

	cases := []struct {
		name string
		p    point
		want bool
	}{
		{"inside", point{150, 120}, true},
		{"top-left corner", point{100, 100}, true},
		{"right edge exclusive", point{200, 120}, false},
		{"bottom edge exclusive", point{150, 150}, false},
		{"outside left", point{99, 120}, false},
		{"outside above", point{150, 99}, false},
	}
	for _, c := range cases {
		if got := b.tapped([]point{c.p}); got != c.want {
			t.Errorf("%s: tapped(%v) = %v, want %v", c.name, c.p, got, c.want)
		}
	}
}

func TestHandleButtonsRunsOnlyHitAction(t *testing.T) {
	var hits []string
	buttons := []button{
		{label: "a", rect: image.Rect(0, 0, 50, 50), action: func() { hits = append(hits, "a") }},
		{label: "b", rect: image.Rect(60, 0, 110, 50), action: func() { hits = append(hits, "b") }},
	}

	if !handleButtons(buttons, []point{{70, 20}}) {
		t.Fatal("tap on b was not handled")
	}
	if len(hits) != 1 || hits[0] != "b" {
		t.Fatalf("hits = %v, want [b]", hits)
	}

	hits = nil
	if handleButtons(buttons, []point{{300, 300}}) {
		t.Fatal("tap outside every button was handled")
	}
	if len(hits) != 0 {
		t.Fatalf("hits = %v, want none", hits)
	}
}

// Every button of every screen must be reachable: inside the logical screen
// and not overlapping the text it would cover.
func TestButtonLayoutsFitScreen(t *testing.T) {
	g := &Game{}
	screens := map[string][]button{
		"menu":     g.menuButtons(),
		"join":     g.joinButtons(),
		"cancel":   g.cancelButtons(func() {}),
		"playing":  g.menuButtonButtons(),
		"gameover": g.gameOverButtons(),
	}
	screen := image.Rect(0, 0, screenWidth, screenHeight)

	for name, buttons := range screens {
		if len(buttons) == 0 {
			t.Errorf("%s: no buttons", name)
		}
		seen := map[image.Point]string{}
		for _, b := range buttons {
			if b.label == "" {
				t.Errorf("%s: button without label at %v", name, b.rect)
			}
			if b.action == nil {
				t.Errorf("%s: button %q without action", name, b.label)
			}
			if !b.rect.In(screen) {
				t.Errorf("%s: button %q at %v is outside the screen", name, b.label, b.rect)
			}
			// Two buttons must not share a top-left corner, which would mean
			// the layout collapsed.
			if other, ok := seen[b.rect.Min]; ok {
				t.Errorf("%s: %q overlaps %q", name, b.label, other)
			}
			seen[b.rect.Min] = b.label
		}
	}
}

func TestJoinInputKeypad(t *testing.T) {
	g := &Game{}

	for _, ch := range []string{"A", "B", "2", "9"} {
		g.typeJoinChar(ch)
	}
	if g.joinInput != "AB29" {
		t.Fatalf("joinInput = %q, want AB29", g.joinInput)
	}

	// A fifth character is ignored.
	g.typeJoinChar("X")
	if g.joinInput != "AB29" {
		t.Fatalf("joinInput = %q, want AB29 (no fifth character)", g.joinInput)
	}

	g.backspaceJoin()
	if g.joinInput != "AB2" {
		t.Fatalf("joinInput = %q, want AB2", g.joinInput)
	}

	g.joinInput = ""
	g.backspaceJoin()
	if g.joinInput != "" {
		t.Fatalf("joinInput = %q, want empty", g.joinInput)
	}
}

func TestClampPaddleY(t *testing.T) {
	const height = 100.0
	cases := []struct {
		name string
		y    float64
		want float64
	}{
		{"middle", 300, 250},
		{"top edge", 0, 0},
		{"top overflow", -80, 0},
		{"bottom edge", screenHeight, screenHeight - height},
		{"bottom overflow", 2000, screenHeight - height},
	}
	for _, c := range cases {
		if got := clampPaddleY(c.y, height); got != c.want {
			t.Errorf("%s: clampPaddleY(%v) = %v, want %v", c.name, c.y, got, c.want)
		}
	}
}
