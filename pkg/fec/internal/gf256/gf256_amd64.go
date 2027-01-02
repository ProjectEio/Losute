//go:build amd64

package gf256

import (
	"crypto/subtle"

	"golang.org/x/sys/cpu"
)

var (
	hasSSSE3  = cpu.X86.HasSSSE3
	gfLoTable [256][16]byte
	gfHiTable [256][16]byte
)

func init() {
	if !hasSSSE3 {
		return
	}
	for c := 1; c < 256; c++ {
		for n := range 16 {
			gfLoTable[c][n] = gfMulTable[c][n]
			gfHiTable[c][n] = gfMulTable[c][n<<4]
		}
	}
}

//go:noescape
func gfAddMulSSSE3(dst, src, lo, hi *byte, n int)

// AddMul adds the scaled source to dst. The source must cover all of dst.
func AddMul(dst, src []byte, coeff byte) {
	if coeff == 0 || len(dst) == 0 {
		return
	}
	n := len(dst)
	if coeff == 1 {
		subtle.XORBytes(dst, dst, src[:n])
		return
	}
	if hasSSSE3 && n >= 16 {
		gfAddMulSSSE3(&dst[0], &src[0], &gfLoTable[coeff][0], &gfHiTable[coeff][0], n)
		return
	}
	gfAddMulFallback(dst, src, coeff)
}
