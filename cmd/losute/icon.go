//go:build ignore

// Run by go generate to package the same artwork for the tray, Explorer and browser.
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"os"

	"golang.org/x/image/draw"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}
func main() {
	f, err := os.Open("../../web/public/mascot.png")
	check(err)
	defer f.Close()
	original, err := png.Decode(f)
	check(err)
	// Square framing for small system icons, in the source artwork's coordinates.
	crop := image.Rect(120, 0, 608, 488)
	sizes := []int{16, 24, 32, 48, 64, 128, 256}
	var table, images bytes.Buffer
	put := func(v any) { check(binary.Write(&table, binary.LittleEndian, v)) }
	put([3]uint16{0, 1, uint16(len(sizes))})
	for _, n := range sizes {
		img := image.NewRGBA(image.Rect(0, 0, n, n))
		draw.CatmullRom.Scale(img, img.Bounds(), original, crop, draw.Src, nil)
		var data bytes.Buffer
		check(png.Encode(&data, img))
		put([4]byte{byte(n), byte(n), 0, 0})
		put([2]uint16{1, 32})
		put([2]uint32{uint32(data.Len()), uint32(6 + 16*len(sizes) + images.Len())})
		images.Write(data.Bytes())
		if n == 128 {
			check(os.WriteFile("../../web/public/losute.png", data.Bytes(), 0644))
		}
	}
	check(os.WriteFile("losute.ico", append(table.Bytes(), images.Bytes()...), 0644))
}
