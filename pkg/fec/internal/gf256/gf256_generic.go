//go:build !amd64

package gf256

// AddMul adds the scaled source to dst. The source must cover all of dst.
func AddMul(dst, src []byte, coeff byte) {
	gfAddMulFallback(dst, src, coeff)
}
