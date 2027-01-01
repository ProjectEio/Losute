//go:build amd64

#include "textflag.h"

// func gfAddMulSSSE3(dst, src, lo, hi *byte, n int)
// Processes 16 bytes per iteration (32-byte unrolled loop) using SSSE3 PSHUFB.
TEXT ·gfAddMulSSSE3(SB), NOSPLIT, $0-40
	MOVQ dst+0(FP), DI
	MOVQ src+8(FP), SI
	MOVQ lo+16(FP), AX
	MOVQ hi+24(FP), BX
	MOVQ n+32(FP), CX

	MOVOU (AX), X0       // lo LUT (16 bytes)
	MOVOU (BX), X1       // hi LUT (16 bytes)
	MOVQ  $0x0f0f0f0f0f0f0f0f, R8
	MOVQ  R8, X2
	PUNPCKLQDQ X2, X2    // mask = 0x0f repeated 16 times

	CMPQ CX, $32
	JL   check16

loop32:
	MOVOU (SI), X3
	MOVOU 16(SI), X8
	MOVOA X3, X4
	MOVOA X8, X9
	PAND  X2, X3
	PSRLW $4, X4
	PAND  X2, X4
	PAND  X2, X8
	PSRLW $4, X9
	PAND  X2, X9

	MOVOA X0, X5
	MOVOA X1, X6
	PSHUFB X3, X5
	PSHUFB X4, X6
	PXOR   X6, X5
	MOVOU (DI), X7
	PXOR  X5, X7
	MOVOU X7, (DI)

	MOVOA X0, X10
	MOVOA X1, X11
	PSHUFB X8, X10
	PSHUFB X9, X11
	PXOR   X11, X10
	MOVOU 16(DI), X12
	PXOR  X10, X12
	MOVOU X12, 16(DI)

	ADDQ $32, SI
	ADDQ $32, DI
	SUBQ $32, CX
	CMPQ CX, $32
	JGE  loop32

check16:
	CMPQ CX, $16
	JL   tail

loop16:
	MOVOU (SI), X3       // src[i..i+15]
	MOVOA X3, X4
	PAND  X2, X3         // lo nibbles
	PSRLW $4, X4
	PAND  X2, X4         // hi nibbles

	MOVOA X0, X5
	PSHUFB X3, X5        // mul(lo)
	MOVOA X1, X6
	PSHUFB X4, X6        // mul(hi)
	PXOR   X6, X5        // mul(src)

	MOVOU (DI), X7       // dst[i..i+15]
	PXOR  X5, X7
	MOVOU X7, (DI)

	ADDQ $16, SI
	ADDQ $16, DI
	SUBQ $16, CX

tail:
	TESTQ CX, CX
	JZ    done
tail_byte:
	MOVBLZX (SI), R9
	MOVQ    R9, R10
	ANDQ    $0x0f, R9
	SHRQ    $4, R10
	MOVB    (AX)(R9*1), R11
	XORB    (BX)(R10*1), R11
	XORB    R11, (DI)
	INCQ    SI
	INCQ    DI
	DECQ    CX
	JNZ     tail_byte

done:
	RET
