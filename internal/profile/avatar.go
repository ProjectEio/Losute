// Package profile defines the small, metadata-free JPEG shared in a room.
package profile

import (
	"bytes"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"

	"golang.org/x/image/draw"
)

const (
	MaxBytes = 8 << 10
	size     = 96
)

// Thumbnail discards the original file, including its EXIF and path.
func Thumbnail(src io.Reader) []byte {
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(src, limit+1))
	if err != nil || len(data) > limit {
		return nil
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 2048 || config.Height > 2048 {
		return nil
	}
	original, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	w, h := config.Width, config.Height
	x, y := max(0, (w-h)/2), max(0, (h-w)/2)
	side := min(w, h)
	thumb := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.Draw(thumb, thumb.Bounds(), image.White, image.Point{}, draw.Src)
	draw.CatmullRom.Scale(thumb, thumb.Bounds(), original, image.Rect(x, y, x+side, y+side), draw.Over, nil)
	var out bytes.Buffer
	for _, quality := range []int{86, 65} {
		out.Reset()
		if jpeg.Encode(&out, thumb, &jpeg.Options{Quality: quality}) == nil && out.Len() <= MaxBytes {
			return out.Bytes()
		}
	}
	return nil
}

func Valid(data []byte) bool {
	if len(data) == 0 || len(data) > MaxBytes {
		return false
	}
	c, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || c.Width != size || c.Height != size {
		return false
	}
	_, err = jpeg.Decode(bytes.NewReader(data))
	return err == nil
}
