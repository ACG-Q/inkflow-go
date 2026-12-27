package core

import (
	"image"
	"testing"
)

func opaqueWhite(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	return img
}

func TestApplyPaperTextureBlendsWithoutChangingOpacity(t *testing.T) {
	img := opaqueWhite(160, 120)
	ApplyPaperTexture(img, 42)

	changed := false
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i+3] != 255 {
			t.Fatalf("alpha changed at pixel %d: %d", i/4, img.Pix[i+3])
		}
		if img.Pix[i] != 255 || img.Pix[i+1] != 255 || img.Pix[i+2] != 255 {
			changed = true
			break
		}
	}
	if !changed {
		t.Fatal("expected paper texture to blend some pixels")
	}
}

func TestApplyPaperTextureIsDeterministic(t *testing.T) {
	a := opaqueWhite(120, 90)
	b := opaqueWhite(120, 90)
	ApplyPaperTexture(a, 7)
	ApplyPaperTexture(b, 7)
	for i := range a.Pix {
		if a.Pix[i] != b.Pix[i] {
			t.Fatalf("same seed produced different pixels at %d", i)
		}
	}
}
