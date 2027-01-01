package fec

import "crypto/subtle"

// GF(2^8) arithmetic with primitive polynomial x^8 + x^4 + x^3 + x^2 + 1 (0x11d).
var (
	gfExp      [512]byte
	gfLog      [256]byte
	gfMulTable [256][256]byte
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(x)
		gfLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11d
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
	for c := 1; c < 256; c++ {
		logC := int(gfLog[c])
		for v := 1; v < 256; v++ {
			gfMulTable[c][v] = gfExp[int(gfLog[v])+logC]
		}
	}
}

func gfMul(a, b byte) byte {
	return gfMulTable[a][b]
}

func gfInv(a byte) byte {
	if a == 0 {
		panic("fec: zero has no inverse in GF(2^8)")
	}
	return gfExp[255-int(gfLog[a])]
}

// gfAddMulFallback computes dst[i] ^= coeff * src[i] for non-SIMD paths.
func gfAddMulFallback(dst, src []byte, coeff byte) {
	if coeff == 0 || len(dst) == 0 {
		return
	}
	n := len(dst)
	src = src[:n]
	if coeff == 1 {
		subtle.XORBytes(dst, dst, src)
		return
	}
	tbl := &gfMulTable[coeff]
	i := 0
	for ; i+4 <= n; i += 4 {
		dst[i] ^= tbl[src[i]]
		dst[i+1] ^= tbl[src[i+1]]
		dst[i+2] ^= tbl[src[i+2]]
		dst[i+3] ^= tbl[src[i+3]]
	}
	for ; i < n; i++ {
		dst[i] ^= tbl[src[i]]
	}
}
