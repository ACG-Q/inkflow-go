package core

import (
	"bytes"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"math"
	"math/rand"
	"sync"
)

const (
	// MaxPaperTextureDimension and MaxPaperTexturePixels bound the public
	// paper texture endpoint so arbitrary query sizes cannot allocate
	// unbounded memory.
	MaxPaperTextureDimension = 8192
	MaxPaperTexturePixels    = 6_000_000

	maxPaperTextureCacheEntries = 4
	maxPaperTextureCacheBytes   = 64 << 20
	paperTextureSeed            = 20260714
)

// ErrInvalidPaperTextureSize is returned when a requested texture size is out
// of the supported bounds.
var ErrInvalidPaperTextureSize = errors.New("invalid paper texture size")

func Compose(bg, textLayer *image.RGBA, seed int64) *image.RGBA {
	b := bg.Bounds()
	out := image.NewRGBA(b)
	draw.Draw(out, b, bg, b.Min, draw.Src)
	draw.Draw(out, b, textLayer, b.Min, draw.Over)
	return out
}

// ValidatePaperTextureSize checks whether width and height are valid for the
// paper texture endpoint.
func ValidatePaperTextureSize(width, height int) error {
	if width < 1 || height < 1 ||
		width > MaxPaperTextureDimension || height > MaxPaperTextureDimension ||
		width*height > MaxPaperTexturePixels {
		return ErrInvalidPaperTextureSize
	}
	return nil
}

// blendOverlayPixel composites a straight-alpha source pixel over a
// straight-alpha NRGBA destination pixel.
func blendOverlayPixel(img *image.NRGBA, offset int, r, g, b, a uint8) {
	if a == 0 {
		return
	}
	sa := float64(a) / 255
	da := float64(img.Pix[offset+3]) / 255
	oa := sa + da*(1-sa)
	if oa <= 0 {
		return
	}
	blend := func(src, dst uint8) uint8 {
		v := (float64(src)*sa + float64(dst)*da*(1-sa)) / oa
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(math.Round(v))
	}
	img.Pix[offset] = blend(r, img.Pix[offset])
	img.Pix[offset+1] = blend(g, img.Pix[offset+1])
	img.Pix[offset+2] = blend(b, img.Pix[offset+2])
	img.Pix[offset+3] = uint8(math.Round(oa * 255))
}

func drawTextureLine(img *image.NRGBA, x0, y0, x1, y1 int, r, g, b, a uint8) {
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
			blendOverlayPixel(img, img.PixOffset(x0, y0), r, g, b, a)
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

// buildPaperTexture draws the subtle paper grain as a transparent overlay.
// The same image is served to the signing page preview and composited onto
// signed images, so preview and download use identical texture pixels.
func buildPaperTexture(width, height int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	// Base warm paper wash, rgba(248, 245, 230, 0.12).
	const washAlpha = 31
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = 248
		img.Pix[i+1] = 245
		img.Pix[i+2] = 230
		img.Pix[i+3] = washAlpha
	}

	rng := rand.New(rand.NewSource(paperTextureSeed))
	b := img.Bounds()
	// Fibers.
	for i := 0; i < 200; i++ {
		x0 := rng.Intn(width)
		y0 := rng.Intn(height)
		x1 := rng.Intn(width)
		y1 := rng.Intn(height)
		a := uint8(math.Round(rng.Float64() * 0.08 * 255))
		if a == 0 {
			continue
		}
		drawTextureLine(img, x0, y0, x1, y1, 100, 80, 50, a)
	}
	// Dots.
	for i := 0; i < 800; i++ {
		x := b.Min.X + rng.Intn(width)
		y := b.Min.Y + rng.Intn(height)
		a := uint8(math.Round(rng.Float64() * 0.1 * 255))
		if a == 0 {
			continue
		}
		blendOverlayPixel(img, img.PixOffset(x, y), 80, 60, 40, a)
	}
	return img
}

func encodePaperTexture(img *image.NRGBA) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type paperTextureKey struct {
	width  int
	height int
}

type paperTextureEntry struct {
	img  *image.NRGBA
	png  []byte
	size int
}

var paperTextureCache = struct {
	sync.Mutex
	entries map[paperTextureKey]*paperTextureEntry
	order   []paperTextureKey
	bytes   int
}{
	entries: map[paperTextureKey]*paperTextureEntry{},
}

func cachedPaperTexture(width, height int) (*image.NRGBA, []byte, bool) {
	key := paperTextureKey{width, height}
	paperTextureCache.Lock()
	defer paperTextureCache.Unlock()
	entry, ok := paperTextureCache.entries[key]
	if !ok {
		return nil, nil, false
	}
	return entry.img, entry.png, true
}

func storePaperTexture(width, height int, entry *paperTextureEntry) {
	if entry.size > maxPaperTextureCacheBytes {
		return
	}
	key := paperTextureKey{width, height}
	paperTextureCache.Lock()
	defer paperTextureCache.Unlock()
	if _, ok := paperTextureCache.entries[key]; ok {
		return
	}
	for len(paperTextureCache.entries) >= maxPaperTextureCacheEntries ||
		paperTextureCache.bytes+entry.size > maxPaperTextureCacheBytes {
		if len(paperTextureCache.order) == 0 {
			break
		}
		oldest := paperTextureCache.order[0]
		paperTextureCache.order = paperTextureCache.order[1:]
		if old, ok := paperTextureCache.entries[oldest]; ok {
			delete(paperTextureCache.entries, oldest)
			paperTextureCache.bytes -= old.size
		}
	}
	paperTextureCache.entries[key] = entry
	paperTextureCache.order = append(paperTextureCache.order, key)
	paperTextureCache.bytes += entry.size
}

func paperTexture(width, height int) (*image.NRGBA, []byte, error) {
	if img, pngBytes, ok := cachedPaperTexture(width, height); ok {
		return img, pngBytes, nil
	}
	img := buildPaperTexture(width, height)
	pngBytes, err := encodePaperTexture(img)
	if err != nil {
		return nil, nil, err
	}
	entry := &paperTextureEntry{
		img:  img,
		png:  pngBytes,
		size: len(img.Pix) + len(pngBytes) + 128,
	}
	storePaperTexture(width, height, entry)
	return img, pngBytes, nil
}

// GetPaperTexture returns the cached paper texture overlay for the given size.
func GetPaperTexture(width, height int) (*image.NRGBA, error) {
	if err := ValidatePaperTextureSize(width, height); err != nil {
		return nil, err
	}
	img, _, err := paperTexture(width, height)
	return img, err
}

// GetPaperTexturePNG returns the cached PNG encoding of the paper texture.
func GetPaperTexturePNG(width, height int) ([]byte, error) {
	if err := ValidatePaperTextureSize(width, height); err != nil {
		return nil, err
	}
	_, pngBytes, err := paperTexture(width, height)
	return pngBytes, err
}

// ApplyPaperTexture overlays the shared paper texture onto an opaque RGBA
// image. It matches the texture served by GetPaperTexturePNG, so signing page
// previews and signed images look the same.
func ApplyPaperTexture(img *image.RGBA) error {
	if img == nil || img.Bounds().Empty() {
		return nil
	}
	b := img.Bounds()
	var tex *image.NRGBA
	if ValidatePaperTextureSize(b.Dx(), b.Dy()) == nil {
		var err error
		tex, err = GetPaperTexture(b.Dx(), b.Dy())
		if err != nil {
			return err
		}
	} else {
		tex = buildPaperTexture(b.Dx(), b.Dy())
	}

	tb := tex.Bounds()
	for y := 0; y < tb.Dy(); y++ {
		srcRow := tb.Min.Y + y
		dstY := b.Min.Y + y
		for x := 0; x < tb.Dx(); x++ {
			srcOff := tex.PixOffset(tb.Min.X+x, srcRow)
			a := uint32(tex.Pix[srcOff+3])
			if a == 0 {
				continue
			}
			dstOff := img.PixOffset(b.Min.X+x, dstY)
			ia := 255 - a
			img.Pix[dstOff] = uint8((uint32(tex.Pix[srcOff])*a + uint32(img.Pix[dstOff])*ia + 127) / 255)
			img.Pix[dstOff+1] = uint8((uint32(tex.Pix[srcOff+1])*a + uint32(img.Pix[dstOff+1])*ia + 127) / 255)
			img.Pix[dstOff+2] = uint8((uint32(tex.Pix[srcOff+2])*a + uint32(img.Pix[dstOff+2])*ia + 127) / 255)
		}
	}
	return nil
}
