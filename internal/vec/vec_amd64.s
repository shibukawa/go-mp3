// Copyright 2026 The go-mp3 Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//go:build !purego
// +build !purego

#include "textflag.h"

// Only SSE2 instructions are used, as SSE2 is always available on amd64.

// HSUM calculates (a0 + a2) + (a1 + a3) of acc = (a0, a1, a2, a3) and stores
// the result to the lowest element of acc.
#define HSUM(acc, tmp) \
	MOVHLPS acc, tmp       \
	ADDPS   tmp, acc       \
	PSHUFD  $0x55, acc, tmp \
	ADDSS   tmp, acc

// func matVec(dst, mat, x []float32)
//
// Multiple rows are processed at once so that the additions of one row don't
// have to wait for the previous additions of the same row.
TEXT ·matVec(SB), NOSPLIT, $0-72
	MOVQ dst_base+0(FP), DI
	MOVQ dst_len+8(FP), CX // The number of the rows
	MOVQ mat_base+24(FP), SI
	MOVQ x_base+48(FP), DX
	MOVQ x_len+56(FP), R9
	SHLQ $2, R9            // The size of a row in bytes

	CMPQ CX, $4
	JLT  tworowscheck

fourrows:
	LEAQ  (SI)(R9*1), R10 // The second row
	LEAQ  (R10)(R9*1), R11 // The third row
	LEAQ  (R11)(R9*1), R12 // The fourth row
	XORPS X0, X0
	XORPS X1, X1
	XORPS X2, X2
	XORPS X3, X3
	XORQ  AX, AX

fourrowsloop:
	MOVUPS (DX)(AX*1), X4
	MOVUPS (SI)(AX*1), X5
	MOVUPS (R10)(AX*1), X6
	MOVUPS (R11)(AX*1), X7
	MOVUPS (R12)(AX*1), X8
	MULPS  X4, X5
	MULPS  X4, X6
	MULPS  X4, X7
	MULPS  X4, X8
	ADDPS  X5, X0
	ADDPS  X6, X1
	ADDPS  X7, X2
	ADDPS  X8, X3
	ADDQ   $16, AX
	CMPQ   AX, R9
	JNE    fourrowsloop

	LEAQ (R12)(R9*1), SI

	HSUM(X0, X4)
	HSUM(X1, X5)
	HSUM(X2, X6)
	HSUM(X3, X7)
	MOVSS X0, (DI)
	MOVSS X1, 4(DI)
	MOVSS X2, 8(DI)
	MOVSS X3, 12(DI)
	ADDQ  $16, DI

	SUBQ $4, CX
	CMPQ CX, $4
	JGE  fourrows

tworowscheck:
	CMPQ CX, $2
	JLT  lastrow

	LEAQ  (SI)(R9*1), R10 // The second row
	XORPS X0, X0
	XORPS X1, X1
	XORQ  AX, AX

tworowsloop:
	MOVUPS (DX)(AX*1), X4
	MOVUPS (SI)(AX*1), X5
	MOVUPS (R10)(AX*1), X6
	MULPS  X4, X5
	MULPS  X4, X6
	ADDPS  X5, X0
	ADDPS  X6, X1
	ADDQ   $16, AX
	CMPQ   AX, R9
	JNE    tworowsloop

	LEAQ (R10)(R9*1), SI

	HSUM(X0, X4)
	HSUM(X1, X5)
	MOVSS X0, (DI)
	MOVSS X1, 4(DI)
	ADDQ  $8, DI
	SUBQ  $2, CX

lastrow:
	TESTQ CX, CX
	JZ    done
	XORPS X0, X0
	XORQ  AX, AX

lastrowloop:
	MOVUPS (DX)(AX*1), X4
	MOVUPS (SI)(AX*1), X5
	MULPS  X4, X5
	ADDPS  X5, X0
	ADDQ   $16, AX
	CMPQ   AX, R9
	JNE    lastrowloop

	HSUM(X0, X4)
	MOVSS X0, (DI)

done:
	RET

// func addMul(dst, a, b []float32)
TEXT ·addMul(SB), NOSPLIT, $0-72
	MOVQ dst_base+0(FP), DI
	MOVQ dst_len+8(FP), CX
	MOVQ a_base+24(FP), SI
	MOVQ b_base+48(FP), DX
	SHLQ $2, CX            // The size in bytes
	XORQ AX, AX

loop:
	MOVUPS (SI)(AX*1), X1
	MOVUPS (DX)(AX*1), X2
	MOVUPS (DI)(AX*1), X0
	MULPS  X2, X1
	ADDPS  X1, X0
	MOVUPS X0, (DI)(AX*1)
	ADDQ   $16, AX
	CMPQ   AX, CX
	JNE    loop
	RET

// func pow34Abs(dst, src []float32) float32
TEXT ·pow34Abs(SB), NOSPLIT, $0-52
	MOVQ dst_base+0(FP), DI
	MOVQ src_base+24(FP), SI
	MOVQ src_len+32(FP), CX
	SHLQ $2, CX             // The size in bytes
	XORQ AX, AX

	// X7 = 0x7fffffff to clear the sign bits
	PCMPEQL X7, X7
	PSRLL   $1, X7
	XORPS   X6, X6 // The maximum values

loop:
	MOVUPS (SI)(AX*1), X0
	ANDPS  X7, X0
	SQRTPS X0, X1
	MULPS  X1, X0
	SQRTPS X0, X0
	MOVUPS X0, (DI)(AX*1)
	MAXPS  X0, X6
	ADDQ   $16, AX
	CMPQ   AX, CX
	JNE    loop

	MOVHLPS X6, X0
	MAXPS   X0, X6
	PSHUFD  $0x55, X6, X0
	MAXSS   X0, X6
	MOVSS   X6, ret+48(FP)
	RET

// func quantize(dst []int32, src []float32, step, rounding float32)
TEXT ·quantize(SB), NOSPLIT, $0-56
	MOVQ   dst_base+0(FP), DI
	MOVQ   src_base+24(FP), SI
	MOVQ   src_len+32(FP), CX
	MOVSS  step+48(FP), X6
	MOVSS  rounding+52(FP), X7
	SHUFPS $0, X6, X6
	SHUFPS $0, X7, X7
	SHLQ   $2, CX              // The size in bytes
	XORQ   AX, AX

loop:
	MOVUPS    (SI)(AX*1), X0
	MULPS     X6, X0
	ADDPS     X7, X0
	CVTTPS2PL X0, X0
	MOVOU     X0, (DI)(AX*1)
	ADDQ      $16, AX
	CMPQ      AX, CX
	JNE       loop
	RET

// func pairCosts(acc *[PairCostLanes]int16, costs *[256][PairCostLanes]int16, ix []int32) int32
TEXT ·pairCosts(SB), NOSPLIT, $0-44
	MOVQ  acc+0(FP), DI
	MOVQ  costs+8(FP), SI
	MOVQ  ix_base+16(FP), DX
	MOVQ  ix_len+24(FP), CX
	SHRQ  $1, CX             // The number of the pairs
	MOVOU (DI), X0
	MOVOU 16(DI), X1
	MOVOU 32(DI), X2
	MOVOU 48(DI), X3
	XORL  R8, R8             // The maximum value
	MOVL  $15, R9

loop:
	MOVL (DX), AX
	MOVL 4(DX), BX
	ADDQ $8, DX

	// R8 = max(R8, AX, BX)
	CMPL    AX, R8
	CMOVLHI AX, R8
	CMPL    BX, R8
	CMOVLHI BX, R8

	// AX = min(AX, 15), BX = min(BX, 15)
	// The comparisons are unsigned so that the index is always in the range
	// even if a value is negative unexpectedly.
	CMPL    AX, R9
	CMOVLHI R9, AX
	CMPL    BX, R9
	CMOVLHI R9, BX

	// A row has 64 bytes.
	SHLL  $4, AX
	ORL   BX, AX
	SHLQ  $6, AX
	MOVOU (SI)(AX*1), X4
	MOVOU 16(SI)(AX*1), X5
	MOVOU 32(SI)(AX*1), X6
	MOVOU 48(SI)(AX*1), X7
	PADDW X4, X0
	PADDW X5, X1
	PADDW X6, X2
	PADDW X7, X3

	DECQ CX
	JNZ  loop

	MOVOU X0, (DI)
	MOVOU X1, 16(DI)
	MOVOU X2, 32(DI)
	MOVOU X3, 48(DI)
	MOVL  R8, ret+40(FP)
	RET

// func minMaskedDiff(a, b, mask *[PairCostLanes]int16) int16
TEXT ·minMaskedDiff(SB), NOSPLIT, $0-26
	MOVQ  a+0(FP), DI
	MOVQ  b+8(FP), SI
	MOVQ  mask+16(FP), DX
	MOVOU (DI), X0
	MOVOU 16(DI), X1
	MOVOU 32(DI), X2
	MOVOU 48(DI), X3
	MOVOU (SI), X4
	MOVOU 16(SI), X5
	MOVOU 32(SI), X6
	MOVOU 48(SI), X7
	PSUBW X4, X0
	PSUBW X5, X1
	PSUBW X6, X2
	PSUBW X7, X3
	MOVOU (DX), X4
	MOVOU 16(DX), X5
	MOVOU 32(DX), X6
	MOVOU 48(DX), X7
	POR   X4, X0
	POR   X5, X1
	POR   X6, X2
	POR   X7, X3

	PMINSW X1, X0
	PMINSW X3, X2
	PMINSW X2, X0

	// The minimum value of the 8 elements in X0
	PSHUFD  $0x4e, X0, X1
	PMINSW  X1, X0
	PSHUFLW $0x4e, X0, X1
	PMINSW  X1, X0
	PSHUFLW $0x01, X0, X1
	PMINSW  X1, X0
	MOVQ    X0, AX
	MOVW    AX, ret+24(FP)
	RET
