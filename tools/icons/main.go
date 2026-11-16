// Command icons renders the PWA icons into web/. Run from the repository root:
//
//	go run ./tools/icons
//
// The artwork mirrors the game: two paddles, a dashed center line, and the
// ball, on the same dark background as the page.
package main

import (
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"path/filepath"
)

const (
	bg       = 0x11
	outDir   = "web"
	iconSize = 512.0 // reference geometry; everything scales from here
)

var (
	fg  = color.RGBA{240, 240, 240, 255}
	bad = color.RGBA{0x80, 0x80, 0x80, 255}
)

// scaled returns the drawing for a canvas of the given size. "inset" shrinks
// the artwork into the safe zone that maskable icons require.
func render(size int, inset float64) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			img.SetRGBA(x, y, color.RGBA{bg, bg, bg, 255})
		}
	}

	s := float64(size) / iconSize * inset
	center := float64(size) / 2

	fillRect := func(x0, y0, w, h float64, c color.Color) {
		for y := int(y0); y < int(y0+h); y++ {
			for x := int(x0); x < int(x0+w); x++ {
				if image.Pt(x, y).In(img.Bounds()) {
					img.Set(x, y, c)
				}
			}
		}
	}
	// ball draws a filled circle with a soft edge.
	ball := func(cx, cy, r float64) {
		for y := int(cy - r - 1); y <= int(cy+r+1); y++ {
			for x := int(cx - r - 1); x <= int(cx+r+1); x++ {
				d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
				if d > r+1 || !image.Pt(x, y).In(img.Bounds()) {
					continue
				}
				a := math.Max(0, math.Min(1, r+0.5-d))
				mix(img.At(x, y), fg, a, img, x, y)
			}
		}
	}

	// Paddles, 24x150 at the reference size, inset from the edges.
	paddleW, paddleH := 26*s, 150*s
	paddleX := 62 * s
	middle := center - paddleH/2
	fillRect(paddleX, middle, paddleW, paddleH, fg)
	fillRect(float64(size)-paddleX-paddleW, middle, paddleW, paddleH, fg)

	// Dashed center line: 6x18 dashes with 18 gaps.
	dashW, dashH, gap := 6*s, 18*s, 18*s
	middleX := center - dashW/2
	for y := 0.0; y < float64(size); y += dashH + gap {
		fillRect(middleX, y, dashW, dashH, bad)
	}

	// Ball, in the upper right quadrant like the game's first serve.
	ball(center+78*s, center-86*s, 30*s)
	return img
}

// mix blends c over the pixel at (x, y) with alpha a.
func mix(dst color.Color, c color.RGBA, a float64, img *image.RGBA, x, y int) {
	dr, dg, db, _ := dst.RGBA()
	r0, g0, b0 := float64(dr>>8), float64(dg>>8), float64(db>>8)
	r := uint8(r0 + (float64(c.R)-r0)*a)
	g := uint8(g0 + (float64(c.G)-g0)*a)
	b := uint8(b0 + (float64(c.B)-b0)*a)
	img.SetRGBA(x, y, color.RGBA{r, g, b, 255})
}

func write(path string, img image.Image) {
	f, err := os.Create(path)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %s", path)
}

func main() {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		log.Fatal(err)
	}

	// Regular icons: edge-to-edge artwork.
	write(filepath.Join(outDir, "icon-192.png"), render(192, 1))
	write(filepath.Join(outDir, "icon-512.png"), render(512, 1))

	// Maskable icon: artwork inside the 80% safe zone so launchers can crop it
	// to any shape.
	write(filepath.Join(outDir, "icon-maskable-512.png"), render(512, 0.72))

	// iOS home screen icon: apple-touch-icon must be opaque and square.
	write(filepath.Join(outDir, "apple-touch-icon.png"), render(180, 1))
}
