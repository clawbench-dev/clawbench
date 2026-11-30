package tools

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writePNG encodes an image built by fill into dir/name and returns its path.
func writePNG(t *testing.T, path string, w, h int, fill func(x, y int) color.Color) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, fill(x, y))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode %s: %v", path, err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func solid(c color.Color) func(int, int) color.Color {
	return func(int, int) color.Color { return c }
}

// TestReadTool_DownscalesOversizedBytes pins the byte-triggered path: a phone
// screenshot over the cap must come back downscaled instead of refused.
//
// Random pixels are required: a solid or gradient PNG compresses to a few KB,
// so no realistic dimension gets near the byte cap and the test would silently
// exercise the size path instead.
func TestReadTool_DownscalesOversizedBytes(t *testing.T) {
	env, root := newEnv(t)
	rng := rand.New(rand.NewSource(1))
	noise := func(int, int) color.Color {
		return color.RGBA{uint8(rng.Intn(256)), uint8(rng.Intn(256)), uint8(rng.Intn(256)), 255}
	}
	path := filepath.Join(root, "shot.png")
	writePNG(t, path, 2400, 1800, noise)

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() <= MaxImageBytes {
		t.Fatalf("fixture is only %d bytes; it must exceed the cap to test the byte trigger", info.Size())
	}

	res := mustRun(t, ReadTool{}, env, map[string]any{"path": "shot.png"})
	if res.IsError {
		t.Fatalf("an oversized but decodable image must be downscaled, got %q", res.Text)
	}
	if res.Image == nil || len(res.Image.Data) > MaxImageBytes {
		t.Fatalf("downscaled image must fit the cap, got %v", res.Image)
	}
	if !strings.Contains(res.Text, "downscaled") {
		t.Fatalf("the note must tell the model the image was downscaled, got %q", res.Text)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(res.Image.Data))
	if err != nil {
		t.Fatalf("output must still decode: %v", err)
	}
	if max(cfg.Width, cfg.Height) > maxImageEdge {
		t.Fatalf("output long edge %d exceeds %d", max(cfg.Width, cfg.Height), maxImageEdge)
	}
}

// TestReadTool_DownscalesOversizedDimensions pins the size trigger: a tiny
// file whose dimensions are too large is scaled for token cost, not bytes.
func TestReadTool_DownscalesOversizedDimensions(t *testing.T) {
	env, root := newEnv(t)
	path := filepath.Join(root, "wide.png")
	writePNG(t, path, 4000, 3000, solid(color.RGBA{10, 20, 30, 255}))

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > MaxImageBytes {
		t.Fatalf("fixture is %d bytes; it must stay under the byte cap", info.Size())
	}

	res := mustRun(t, ReadTool{}, env, map[string]any{"path": "wide.png"})
	if res.IsError || res.Image == nil {
		t.Fatalf("unexpected failure: %q", res.Text)
	}
	if !strings.Contains(res.Text, "downscaled") {
		t.Fatalf("a dimension-triggered downscale must be reported, got %q", res.Text)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(res.Image.Data))
	if err != nil {
		t.Fatalf("output must decode: %v", err)
	}
	if max(cfg.Width, cfg.Height) != maxImageEdge {
		t.Fatalf("long edge must be %d, got %dx%d", maxImageEdge, cfg.Width, cfg.Height)
	}
	// Aspect ratio must be preserved.
	if cfg.Width != maxImageEdge || cfg.Height != 1176 {
		t.Fatalf("expected 1568x1176, got %dx%d", cfg.Width, cfg.Height)
	}
}

// TestReadTool_SmallImageUnchanged pins that an in-limit image is returned
// byte-for-byte: re-encoding it would only lose quality.
func TestReadTool_SmallImageUnchanged(t *testing.T) {
	env, root := newEnv(t)
	path := filepath.Join(root, "small.png")
	writePNG(t, path, 100, 100, solid(color.RGBA{200, 50, 50, 255}))
	orig, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	res := mustRun(t, ReadTool{}, env, map[string]any{"path": "small.png"})
	if res.IsError || res.Image == nil {
		t.Fatalf("unexpected failure: %q", res.Text)
	}
	if !bytes.Equal(res.Image.Data, orig) {
		t.Fatal("an in-limit image must be returned unchanged")
	}
	if strings.Contains(res.Text, "downscaled") {
		t.Fatalf("an unchanged image must not claim it was downscaled, got %q", res.Text)
	}
}

// TestReadTool_UndecodableOversizedRejected pins the fallback: a file too big
// to pass and impossible to decode must fail with the original wording rather
// than reach the model as a corrupt picture.
func TestReadTool_UndecodableOversizedRejected(t *testing.T) {
	env, root := newEnv(t)
	path := filepath.Join(root, "broken.png")
	if err := os.WriteFile(path, bytes.Repeat([]byte{0x89, 0x50, 0x4e, 0x47}, MaxImageBytes/4+1), 0o644); err != nil {
		t.Fatal(err)
	}

	res := mustRun(t, ReadTool{}, env, map[string]any{"path": "broken.png"})
	if !res.IsError || !strings.Contains(res.Text, "larger than the") {
		t.Fatalf("an undecodable oversized image must keep the size error, got %q", res.Text)
	}
	if res.Image != nil {
		t.Fatal("no bytes must be handed over on rejection")
	}
}

// TestReadTool_DownscaledMediaTypeMatchesEncoding pins that the declared media
// type follows the re-encoded format, not the source extension.
func TestReadTool_DownscaledMediaTypeMatchesEncoding(t *testing.T) {
	env, root := newEnv(t)
	// A JPEG source may be re-encoded as JPEG; a PNG source as PNG.
	src := image.NewRGBA(image.Rect(0, 0, 4000, 3000))
	for y := 0; y < 3000; y++ {
		for x := 0; x < 4000; x++ {
			src.Set(x, y, color.RGBA{uint8(x % 251), uint8(y % 241), 90, 255})
		}
	}
	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, src, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "photo.jpg"), jb.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	res := mustRun(t, ReadTool{}, env, map[string]any{"path": "photo.jpg"})
	if res.IsError || res.Image == nil {
		t.Fatalf("unexpected failure: %q", res.Text)
	}
	if res.Image.MediaType != "image/jpeg" {
		t.Fatalf("a JPEG source must encode back to JPEG, got %q", res.Image.MediaType)
	}
	_, format, err := image.Decode(bytes.NewReader(res.Image.Data))
	if err != nil {
		t.Fatal(err)
	}
	if format != "jpeg" {
		t.Fatalf("declared %q but bytes decode as %q", res.Image.MediaType, format)
	}
}

// TestReadTool_AnimatedGIFKeepsFirstFrame pins that a large animation comes
// back as its first frame and says so.
func TestReadTool_AnimatedGIFKeepsFirstFrame(t *testing.T) {
	env, root := newEnv(t)
	pal := color.Palette{color.RGBA{255, 0, 0, 255}, color.RGBA{0, 255, 0, 255}}
	var frames []*image.Paletted
	for i := 0; i < 3; i++ {
		p := image.NewPaletted(image.Rect(0, 0, 2000, 1500), pal)
		for j := range p.Pix {
			p.Pix[j] = uint8(i % 2)
		}
		frames = append(frames, p)
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &gif.GIF{Image: frames, Delay: []int{10, 10, 10}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "anim.gif"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	res := mustRun(t, ReadTool{}, env, map[string]any{"path": "anim.gif"})
	if res.IsError || res.Image == nil {
		t.Fatalf("unexpected failure: %q", res.Text)
	}
	if !strings.Contains(res.Text, "first frame") {
		t.Fatalf("the note must say only the first frame is shown, got %q", res.Text)
	}
	_, format, err := image.Decode(bytes.NewReader(res.Image.Data))
	if err != nil {
		t.Fatal(err)
	}
	if format != "png" {
		t.Fatalf("a still re-encode of GIF must be PNG, got %q", format)
	}
}
