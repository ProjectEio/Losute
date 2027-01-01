//go:build !amd64

package fec

func gfAddMulSlice(dst, src []byte, coeff byte) {
	gfAddMulFallback(dst, src, coeff)
}
