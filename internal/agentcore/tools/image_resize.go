package tools

import (
	"bytes"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"

	"golang.org/x/image/draw"
	// Blank import registers the WebP decoder with image.Decode.
	_ "golang.org/x/image/webp"
)

const (
	// maxImageEdge is the long-edge cap image APIs recommend (Anthropic's
	// guidance: anything beyond ~1568px on the long edge is downscaled by the
	// provider anyway, so sending more only costs bytes).
	maxImageEdge = 1568
	// minImageEdge is the floor of the halving retries. Below this the picture
	// has no usable detail left, so failing loudly beats handing the model a
	// blur it will reason about as if it were the real file.
	minImageEdge = 64
	// jpegQuality trades visibility for bytes when the source is already JPEG.
	jpegQuality = 85
)

// shrinkImage downscales an image that exceeds the provider limits.
//
// It returns ok=false when the image is already within both limits (the caller
// must return the original bytes untouched: re-encoding a small picture only
// loses quality) or when it cannot be decoded/compressed under the cap (the
// caller reports the original size error).
//
// The returned text always says the image was downscaled. A model handed a
// thumbnail without being told will describe it as if it saw every detail.
func shrinkImage(data []byte, display, mediaType string) (out []byte, outMediaType, note string, ok bool) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", "", false
	}
	edge := max(cfg.Width, cfg.Height)
	if len(data) <= MaxImageBytes && edge <= maxImageEdge {
		return nil, "", "", false
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", "", false
	}

	outMediaType = "image/png"
	if format == "jpeg" {
		outMediaType = "image/jpeg"
	}

	// GIF sources may be animated; Decode returned only the first frame, which
	// is what the still encoding below keeps.
	framesDropped := format == "gif" && isAnimatedGIF(data)

	target := edge
	if target > maxImageEdge {
		target = maxImageEdge
	}
	for range 4 {
		resized := resizeImage(img, target)
		var buf bytes.Buffer
		if outMediaType == "image/jpeg" {
			err = jpeg.Encode(&buf, resized, &jpeg.Options{Quality: jpegQuality})
		} else {
			err = png.Encode(&buf, resized)
		}
		if err != nil {
			return nil, "", "", false
		}
		if buf.Len() <= MaxImageBytes {
			note = fmt.Sprintf("[image: %s, %s, %d bytes, downscaled to %dx%d (%d bytes)",
				display, mediaType, len(data), resized.Bounds().Dx(), resized.Bounds().Dy(), buf.Len())
			if framesDropped {
				note += "; animated GIF, only the first frame is shown"
			}
			note += " — detail may be lost compared to the original]"
			return buf.Bytes(), outMediaType, note, true
		}
		next := target / 2
		if next < minImageEdge {
			return nil, "", "", false
		}
		target = next
	}
	return nil, "", "", false
}

// resizeImage scales img so its long edge equals edge, with the aspect ratio
// preserved. An image already at or under the target is returned as is.
//
// CatmullRom is used over ApproxBiLinear because downsampling is where the
// difference shows: the model reads text in screenshots, and bilinear aliasing
// on a 3x reduction smears small glyphs while Catmull-Rom keeps them legible.
// The cost is paid once per oversized image.
func resizeImage(img image.Image, edge int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= edge && h <= edge {
		return img
	}
	var dw, dh int
	if w >= h {
		dw, dh = edge, max(1, h*edge/w)
	} else {
		dw, dh = max(1, w*edge/h), edge
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
	return dst
}

// isAnimatedGIF reports whether data holds more than one frame.
func isAnimatedGIF(data []byte) bool {
	g, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		return false
	}
	return len(g.Image) > 1
}
