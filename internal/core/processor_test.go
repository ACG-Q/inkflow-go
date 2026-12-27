package core

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func opaqueWhite(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	return img
}

func TestPaperTexturePNGMatchesCachedOverlay(t *testing.T) {
	tex, err := GetPaperTexture(120, 90)
	if err != nil {
		t.Fatalf("GetPaperTexture: %v", err)
	}
	pngBytes, err := GetPaperTexturePNG(120, 90)
	if err != nil {
		t.Fatalf("GetPaperTexturePNG: %v", err)
	}
	decoded, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("decode texture png: %v", err)
	}
	if decoded.Bounds() != tex.Bounds() {
		t.Fatalf("bounds mismatch: png=%v overlay=%v", decoded.Bounds(), tex.Bounds())
	}
	for y := 0; y < 90; y++ {
		for x := 0; x < 120; x++ {
			got := color.NRGBAModel.Convert(decoded.At(x, y)).(color.NRGBA)
			want := tex.NRGBAAt(x, y)
			if got != want {
				t.Fatalf("texture pixel (%d,%d) mismatch: png=%+v overlay=%+v", x, y, got, want)
			}
		}
	}
}

func resetPaperTextureCacheForTest() {
	paperTextureCache.Lock()
	defer paperTextureCache.Unlock()
	paperTextureCache.entries = map[paperTextureKey]*paperTextureEntry{}
	paperTextureCache.order = nil
	paperTextureCache.bytes = 0
}

func TestPaperTextureIsDeterministic(t *testing.T) {
	a, err := GetPaperTexturePNG(80, 60)
	if err != nil {
		t.Fatal(err)
	}
	resetPaperTextureCacheForTest()
	b, err := GetPaperTexturePNG(80, 60)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("same seed produced different paper textures")
	}
}

func TestValidatePaperTextureSizeRejectsInvalid(t *testing.T) {
	cases := [][2]int{
		{0, 100},
		{100, 0},
		{-1, 100},
		{MaxPaperTextureDimension + 1, 10},
		{3000, 3000},
	}
	for _, tc := range cases {
		if err := ValidatePaperTextureSize(tc[0], tc[1]); err == nil {
			t.Errorf("expected size %dx%d to be rejected", tc[0], tc[1])
		}
	}
	if err := ValidatePaperTextureSize(800, 1100); err != nil {
		t.Errorf("expected 800x1100 to be accepted: %v", err)
	}
}

func TestApplyPaperTextureBlendsWithoutChangingOpacity(t *testing.T) {
	img := opaqueWhite(160, 120)
	if err := ApplyPaperTexture(img); err != nil {
		t.Fatalf("ApplyPaperTexture: %v", err)
	}

	changed := false
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i+3] != 255 {
			t.Fatalf("alpha changed at pixel %d: %d", i/4, img.Pix[i+3])
		}
		if img.Pix[i] != 255 || img.Pix[i+1] != 255 || img.Pix[i+2] != 255 {
			changed = true
		}
	}
	if !changed {
		t.Fatal("expected paper texture to blend pixels")
	}
}

func TestApplyPaperTextureMatchesOverlay(t *testing.T) {
	img := opaqueWhite(100, 70)
	if err := ApplyPaperTexture(img); err != nil {
		t.Fatal(err)
	}
	tex, err := GetPaperTexture(100, 70)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(img.Pix); i += 4 {
		a := uint32(tex.Pix[i+3])
		ia := 255 - a
		for c := 0; c < 3; c++ {
			want := uint8((uint32(tex.Pix[i+c])*a + 255*ia + 127) / 255)
			if img.Pix[i+c] != want {
				t.Fatalf("pixel %d channel %d: got %d want %d", i/4, c, img.Pix[i+c], want)
			}
		}
	}
}

func TestApplyPaperTextureIsDeterministic(t *testing.T) {
	a := opaqueWhite(120, 90)
	b := opaqueWhite(120, 90)
	if err := ApplyPaperTexture(a); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPaperTexture(b); err != nil {
		t.Fatal(err)
	}
	for i := range a.Pix {
		if a.Pix[i] != b.Pix[i] {
			t.Fatalf("same size produced different pixels at %d", i)
		}
	}
}
