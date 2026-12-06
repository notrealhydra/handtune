package library

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"strings"

	_ "image/gif" // register decoders
	_ "image/png"
)

// Thumbnail downsizes a raster image so its longest side is at most size
// pixels and re-encodes it as JPEG. SVG data is returned unchanged. Images
// already smaller than size are returned unchanged too.
func Thumbnail(data []byte, mime string, size int) ([]byte, string, error) {
	if strings.Contains(mime, "svg") {
		return data, "image/svg+xml", nil
	}
	if size < 16 {
		size = 16
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return nil, "", errors.New("library: empty image")
	}
	if w <= size && h <= size {
		return data, mime, nil
	}
	dw, dh := size, size
	if w >= h {
		dh = max(1, h*size/w)
	} else {
		dw = max(1, w*size/h)
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		sy0 := b.Min.Y + y*h/dh
		sy1 := b.Min.Y + (y+1)*h/dh
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		for x := 0; x < dw; x++ {
			sx0 := b.Min.X + x*w/dw
			sx1 := b.Min.X + (x+1)*w/dw
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			var r, g, bl, n uint64
			// Sample at most ~8x8 points per box: plenty for a thumbnail.
			stepY := max(1, (sy1-sy0)/8)
			stepX := max(1, (sx1-sx0)/8)
			for sy := sy0; sy < sy1; sy += stepY {
				for sx := sx0; sx < sx1; sx += stepX {
					cr, cg, cb, _ := img.At(sx, sy).RGBA()
					r += uint64(cr)
					g += uint64(cg)
					bl += uint64(cb)
					n++
				}
			}
			dst.SetRGBA(x, y, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(bl / n >> 8), 255})
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 82}); err != nil {
		return nil, "", err
	}
	return out.Bytes(), "image/jpeg", nil
}
