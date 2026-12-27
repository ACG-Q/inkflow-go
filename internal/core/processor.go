package core

import (
	"image"
	"image/draw"
	"math/rand"
)

func Compose(bg, textLayer *image.RGBA, seed int64) *image.RGBA {
	b := bg.Bounds()
	out := image.NewRGBA(b)
	draw.Draw(out, b, bg, b.Min, draw.Src)
	draw.Draw(out, b, textLayer, b.Min, draw.Over)
	return out
}

// blendOverPixel alpha-blends src (r,g,b) with normalized alpha a (0..1) over
// the opaque pixel at offset. It avoids float math on the per-pixel hot path.
func blendOverPixel(img *image.RGBA, offset int, r, g, b uint8, a float64) {
	if a <= 0 {
		return
	}
	ai := uint32(a*256 + 0.5)
	if ai > 256 {
		ai = 256
	}
	ia := 256 - ai
	img.Pix[offset] = uint8((uint32(r)*ai + uint32(img.Pix[offset])*ia) >> 8)
	img.Pix[offset+1] = uint8((uint32(g)*ai + uint32(img.Pix[offset+1])*ia) >> 8)
	img.Pix[offset+2] = uint8((uint32(b)*ai + uint32(img.Pix[offset+2])*ia) >> 8)
}

func drawTextureLine(img *image.RGBA, x0, y0, x1, y1 int, r, g, b uint8, a float64) {
	dx := absInt(x1 - x0)
	dy := -absInt(y1 - y0)
	sx := -1
	if x0 < x1 {
		sx = 1
	}
	sy := -1
	if y0 < y1 {
		sy = 1
	}
	err := dx + dy
	bounds := img.Bounds()
	for {
		if image.Pt(x0, y0).In(bounds) {
			blendOverPixel(img, img.PixOffset(x0, y0), r, g, b, a)
		}
		if x0 == x1 && y0 == y1 {
			break
		}
		e2 := 2 * err
		if e2 >= dy {
			err += dy
			x0 += sx
		}
		if e2 <= dx {
			err += dx
			y0 += sy
		}
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// ApplyPaperTexture overlays the subtle paper grain used by the signing page
// preview onto an opaque RGBA image. Doing this server-side lets the client
// upload a small text-only layer instead of a full-page noisy PNG.
func ApplyPaperTexture(img *image.RGBA, seed int64) {
	if img == nil || img.Bounds().Empty() {
		return
	}
	rng := rand.New(rand.NewSource(seed))
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()

	// Base warm paper wash, rgba(248, 245, 230, 0.12) over the whole page.
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := img.PixOffset(b.Min.X, y)
		for x := 0; x < w; x++ {
			blendOverPixel(img, row+x*4, 248, 245, 230, 0.12)
		}
	}

	// Fibers.
	for i := 0; i < 200; i++ {
		x0 := b.Min.X + rng.Intn(w)
		y0 := b.Min.Y + rng.Intn(h)
		x1 := b.Min.X + rng.Intn(w)
		y1 := b.Min.Y + rng.Intn(h)
		alpha := rng.Float64() * 0.08
		drawTextureLine(img, x0, y0, x1, y1, 100, 80, 50, alpha)
	}

	// Dots.
	for i := 0; i < 800; i++ {
		x := b.Min.X + rng.Intn(w)
		y := b.Min.Y + rng.Intn(h)
		blendOverPixel(img, img.PixOffset(x, y), 80, 60, 40, rng.Float64()*0.1)
	}
}
