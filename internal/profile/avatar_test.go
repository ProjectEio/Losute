package profile

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

func TestThumbnail(t *testing.T) {
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 320, 240))
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	suffix := []byte("private metadata")
	buf.Write(suffix)
	got := Thumbnail(&buf)
	if !Valid(got) || bytes.Contains(got, suffix) {
		t.Fatal("invalid or unsanitized picture")
	}
	if Valid(got[:len(got)/2]) || Valid(append(got, make([]byte, MaxBytes)...)) || Thumbnail(bytes.NewReader(suffix)) != nil {
		t.Fatal("invalid file accepted")
	}
}
