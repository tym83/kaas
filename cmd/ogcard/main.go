// Command ogcard renders the 1200x630 Open Graph card: speckled paper
// background, the avatar on the right (never upscaled beyond 640 px) and
// the name and role on the left.
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"os"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

const (
	width     = 1200
	height    = 630
	maxAvatar = 640
)

var (
	ink    = color.RGBA{0x11, 0x11, 0x11, 0xff}
	paper  = color.RGBA{0xeb, 0xeb, 0xe8, 0xff}
	bone   = color.RGBA{0xdd, 0xd3, 0xc3, 0xff}
	accent = color.RGBA{0xa9, 0xc1, 0xd6, 0xff}
)

func main() {
	avatarPath := flag.String("avatar", "site/static/img/kvaps-avatar.jpg", "avatar JPEG")
	out := flag.String("out", "site/static/img/og-card.png", "output PNG")
	host := flag.String("host", "kvaps.workshop.aenix.io", "site host printed on the card")
	flag.Parse()
	if err := run(*avatarPath, *out, *host); err != nil {
		fmt.Fprintln(os.Stderr, "ogcard:", err)
		os.Exit(1)
	}
}

func run(avatarPath, out, host string) error {
	f, err := os.Open(avatarPath) //nolint:gosec // build tool, path from flag
	if err != nil {
		return err
	}
	avatar, err := jpeg.Decode(f)
	_ = f.Close()
	if err != nil {
		return fmt.Errorf("decode avatar: %w", err)
	}

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Bounds(), &image.Uniform{paper}, image.Point{}, draw.Src)
	speckle(img)

	// Avatar: fit into the card height with a margin, never above its own
	// size or 640 px.
	const margin = 35
	side := min(height-2*margin, maxAvatar, avatar.Bounds().Dx(), avatar.Bounds().Dy())
	x0 := width - margin - side
	frame := image.Rect(x0-4, margin-4, x0+side+4, margin+side+4)
	draw.Draw(img, frame, &image.Uniform{ink}, image.Point{}, draw.Src)
	dst := image.Rect(x0, margin, x0+side, margin+side)
	xdraw.CatmullRom.Scale(img, dst, avatar, avatar.Bounds(), xdraw.Src, nil)

	// Left column.
	draw.Draw(img, image.Rect(72, 150, 72+96, 150+10), &image.Uniform{accent}, image.Point{}, draw.Src)
	if err := text(img, gobold.TTF, 132, ink, 64, 300, "kvaps"); err != nil {
		return err
	}
	if err := text(img, goregular.TTF, 46, ink, 70, 375, "виртуальный инженер"); err != nil {
		return err
	}
	draw.Draw(img, image.Rect(70, 455, 70+430, 455+48), &image.Uniform{bone}, image.Point{}, draw.Src)
	if err := text(img, gomono.TTF, 24, ink, 86, 487, host); err != nil {
		return err
	}

	w, err := os.Create(out) //nolint:gosec // build tool, path from flag
	if err != nil {
		return err
	}
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(w, img); err != nil {
		_ = w.Close()
		return err
	}
	return w.Close()
}

// speckle scatters small ink dots with a fixed seed, like the site texture.
func speckle(img *image.RGBA) {
	r := rand.New(rand.NewPCG(7, 83)) //nolint:gosec // deterministic texture, not security
	b := img.Bounds()
	for range b.Dx() * b.Dy() / 55 {
		x, y := r.IntN(b.Dx()), r.IntN(b.Dy())
		a := uint8(25 + r.IntN(70)) //nolint:gosec // 25..94 fits uint8
		blend(img, x, y, a)
		if r.IntN(5) == 0 {
			blend(img, x+1, y, a/2)
			blend(img, x, y+1, a/2)
		}
	}
}

func blend(img *image.RGBA, x, y int, a uint8) {
	if !image.Pt(x, y).In(img.Bounds()) {
		return
	}
	c := img.RGBAAt(x, y)
	mix := func(bg, fg uint8) uint8 {
		return uint8((int(bg)*(255-int(a)) + int(fg)*int(a)) / 255) //nolint:gosec // bounded by 255
	}
	img.SetRGBA(x, y, color.RGBA{mix(c.R, ink.R), mix(c.G, ink.G), mix(c.B, ink.B), 0xff})
}

func text(img *image.RGBA, ttf []byte, size float64, c color.Color, x, y int, s string) error {
	ft, err := opentype.Parse(ttf)
	if err != nil {
		return err
	}
	face, err := opentype.NewFace(ft, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return err
	}
	defer func() { _ = face.Close() }()
	d := &font.Drawer{Dst: img, Src: image.NewUniform(c), Face: face, Dot: fixed.P(x, y)}
	d.DrawString(s)
	return nil
}
