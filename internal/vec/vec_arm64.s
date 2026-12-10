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

// The NEON instructions below are encoded by hand, as the assembler of Go 1.26
// doesn't know them: their mnemonics (VFADD, VFMUL, VFMAX, VFSQRT, VFABS,
// VFCVTZS, VFMAXV, VFADDP, VSMIN and VSMINV) were added at Go 1.27.
// The macros can be replaced with the mnemonics after Go 1.26 is no longer
// supported. m, n and d are register numbers.

// FADD Vd.4S, Vn.4S, Vm.4S
#define VFADD4S(m, n, d) WORD $(0x4E20D400 | (m)<<16 | (n)<<5 | (d))

// FMUL Vd.4S, Vn.4S, Vm.4S
#define VFMUL4S(m, n, d) WORD $(0x6E20DC00 | (m)<<16 | (n)<<5 | (d))

// FMAX Vd.4S, Vn.4S, Vm.4S
#define VFMAX4S(m, n, d) WORD $(0x4E20F400 | (m)<<16 | (n)<<5 | (d))

// FSQRT Vd.4S, Vn.4S
#define VFSQRT4S(n, d) WORD $(0x6EA1F800 | (n)<<5 | (d))

// FABS Vd.4S, Vn.4S
#define VFABS4S(n, d) WORD $(0x4EA0F800 | (n)<<5 | (d))

// FCVTZS Vd.4S, Vn.4S
#define VFCVTZS4S(n, d) WORD $(0x4EA1B800 | (n)<<5 | (d))

// FMAXV Sd, Vn.4S
#define VFMAXV4S(n, d) WORD $(0x6E30F800 | (n)<<5 | (d))

// FADDP Sd, Vn.2S
#define FADDP2S(n, d) WORD $(0x7E30D800 | (n)<<5 | (d))

// SMIN Vd.8H, Vn.8H, Vm.8H
#define VSMIN8H(m, n, d) WORD $(0x4E606C00 | (m)<<16 | (n)<<5 | (d))

// SMINV Hd, Vn.8H
#define VSMINV8H(n, d) WORD $(0x4E71A800 | (n)<<5 | (d))

// func matVec(dst, mat, x []float32)
//
// Multiple rows are processed at once so that the additions of one row don't
// have to wait for the previous additions of the same row.
TEXT ·matVec(SB), NOSPLIT, $0-72
	MOVD dst_base+0(FP), R0
	MOVD dst_len+8(FP), R3 // The number of the rows
	MOVD mat_base+24(FP), R1
	MOVD x_base+48(FP), R2
	MOVD x_len+56(FP), R4
	LSR  $2, R4, R4        // The number of the blocks (4 elements) in a row

	CMP $4, R3
	BLT tworowscheck

fourrows:
	ADD  R4<<4, R1, R7              // The second row
	ADD  R4<<4, R7, R8              // The third row
	ADD  R4<<4, R8, R9              // The fourth row
	VEOR V0.B16, V0.B16, V0.B16
	VEOR V1.B16, V1.B16, V1.B16
	VEOR V2.B16, V2.B16, V2.B16
	VEOR V3.B16, V3.B16, V3.B16
	MOVD R2, R5
	MOVD R4, R6

fourrowsloop:
	VLD1.P 16(R5), [V4.S4]
	VLD1.P 16(R1), [V5.S4]
	VLD1.P 16(R7), [V6.S4]
	VLD1.P 16(R8), [V7.S4]
	VLD1.P 16(R9), [V16.S4]
	VFMUL4S(4, 5, 5)
	VFMUL4S(4, 6, 6)
	VFMUL4S(4, 7, 7)
	VFMUL4S(4, 16, 16)
	VFADD4S(5, 0, 0)
	VFADD4S(6, 1, 1)
	VFADD4S(7, 2, 2)
	VFADD4S(16, 3, 3)
	SUBS   $1, R6, R6
	BNE    fourrowsloop

	MOVD R9, R1

	// (a0, a1, a2, a3) -> (a0 + a2) + (a1 + a3)
	VEXT   $8, V0.B16, V0.B16, V4.B16
	VEXT   $8, V1.B16, V1.B16, V5.B16
	VEXT   $8, V2.B16, V2.B16, V6.B16
	VEXT   $8, V3.B16, V3.B16, V7.B16
	VFADD4S(4, 0, 0)
	VFADD4S(5, 1, 1)
	VFADD4S(6, 2, 2)
	VFADD4S(7, 3, 3)
	FADDP2S(0, 0)
	FADDP2S(1, 1)
	FADDP2S(2, 2)
	FADDP2S(3, 3)
	FMOVS  F0, (R0)
	FMOVS  F1, 4(R0)
	FMOVS  F2, 8(R0)
	FMOVS  F3, 12(R0)
	ADD    $16, R0

	SUB $4, R3
	CMP $4, R3
	BGE fourrows

tworowscheck:
	CMP $2, R3
	BLT lastrow

	ADD  R4<<4, R1, R7              // The second row
	VEOR V0.B16, V0.B16, V0.B16
	VEOR V1.B16, V1.B16, V1.B16
	MOVD R2, R5
	MOVD R4, R6

tworowsloop:
	VLD1.P 16(R5), [V4.S4]
	VLD1.P 16(R1), [V5.S4]
	VLD1.P 16(R7), [V6.S4]
	VFMUL4S(4, 5, 5)
	VFMUL4S(4, 6, 6)
	VFADD4S(5, 0, 0)
	VFADD4S(6, 1, 1)
	SUBS   $1, R6, R6
	BNE    tworowsloop

	MOVD R7, R1

	VEXT   $8, V0.B16, V0.B16, V4.B16
	VEXT   $8, V1.B16, V1.B16, V5.B16
	VFADD4S(4, 0, 0)
	VFADD4S(5, 1, 1)
	FADDP2S(0, 0)
	FADDP2S(1, 1)
	FMOVS  F0, (R0)
	FMOVS  F1, 4(R0)
	ADD    $8, R0
	SUB    $2, R3

lastrow:
	CBZ  R3, done
	VEOR V0.B16, V0.B16, V0.B16

lastrowloop:
	VLD1.P 16(R2), [V4.S4]
	VLD1.P 16(R1), [V5.S4]
	VFMUL4S(4, 5, 5)
	VFADD4S(5, 0, 0)
	SUBS   $1, R4, R4
	BNE    lastrowloop

	VEXT   $8, V0.B16, V0.B16, V4.B16
	VFADD4S(4, 0, 0)
	FADDP2S(0, 0)
	FMOVS  F0, (R0)

done:
	RET

// func addMul(dst, a, b []float32)
TEXT ·addMul(SB), NOSPLIT, $0-72
	MOVD dst_base+0(FP), R0
	MOVD dst_len+8(FP), R3
	MOVD a_base+24(FP), R1
	MOVD b_base+48(FP), R2
	LSR  $2, R3, R3

loop:
	VLD1   (R0), [V0.S4]
	VLD1.P 16(R1), [V1.S4]
	VLD1.P 16(R2), [V2.S4]
	VFMUL4S(2, 1, 1)
	VFADD4S(1, 0, 0)
	VST1.P [V0.S4], 16(R0)
	SUBS   $1, R3, R3
	BNE    loop
	RET

// func pow34Abs(dst, src []float32) float32
TEXT ·pow34Abs(SB), NOSPLIT, $0-52
	MOVD dst_base+0(FP), R0
	MOVD src_base+24(FP), R1
	MOVD src_len+32(FP), R3
	LSR  $2, R3, R3
	VEOR V16.B16, V16.B16, V16.B16 // The maximum values

loop:
	VLD1.P 16(R1), [V0.S4]
	VFABS4S(0, 0)
	VFSQRT4S(0, 1)
	VFMUL4S(1, 0, 0)
	VFSQRT4S(0, 0)
	VST1.P [V0.S4], 16(R0)
	VFMAX4S(0, 16, 16)
	SUBS   $1, R3, R3
	BNE    loop

	VFMAXV4S(16, 0)
	FMOVS  F0, ret+48(FP)
	RET

// func quantize(dst []int32, src []float32, step, rounding float32)
TEXT ·quantize(SB), NOSPLIT, $0-56
	MOVD  dst_base+0(FP), R0
	MOVD  src_base+24(FP), R1
	MOVD  src_len+32(FP), R3
	FMOVS step+48(FP), F0
	FMOVS rounding+52(FP), F1
	FMOVS F0, R4
	FMOVS F1, R5
	VDUP  R4, V16.S4
	VDUP  R5, V17.S4
	LSR   $2, R3, R3

loop:
	VLD1.P  16(R1), [V0.S4]
	VFMUL4S(16, 0, 0)
	VFADD4S(17, 0, 0)
	VFCVTZS4S(0, 0)
	VST1.P  [V0.S4], 16(R0)
	SUBS    $1, R3, R3
	BNE     loop
	RET

// func pairCosts(acc *[PairCostLanes]int16, costs *[256][PairCostLanes]int16, ix []int32) int32
TEXT ·pairCosts(SB), NOSPLIT, $0-44
	MOVD acc+0(FP), R0
	MOVD costs+8(FP), R1
	MOVD ix_base+16(FP), R2
	MOVD ix_len+24(FP), R3
	LSR  $1, R3, R3      // The number of the pairs
	VLD1 (R0), [V0.H8, V1.H8, V2.H8, V3.H8]
	MOVD $0, R4          // The maximum value
	MOVD $15, R9

loop:
	MOVWU (R2), R5
	MOVWU 4(R2), R6
	ADD   $8, R2

	// R4 = max(R4, R5, R6)
	CMPW  R4, R5
	CSELW HI, R5, R4, R4
	CMPW  R4, R6
	CSELW HI, R6, R4, R4

	// R5 = min(R5, 15), R6 = min(R6, 15)
	// The comparisons are unsigned so that the index is always in the range
	// even if a value is negative unexpectedly.
	CMPW  R9, R5
	CSELW HI, R9, R5, R5
	CMPW  R9, R6
	CSELW HI, R9, R6, R6

	// A row has 64 bytes.
	ADD  R5<<4, R6, R7
	ADD  R7<<6, R1, R8
	VLD1 (R8), [V4.H8, V5.H8, V6.H8, V7.H8]
	VADD V4.H8, V0.H8, V0.H8
	VADD V5.H8, V1.H8, V1.H8
	VADD V6.H8, V2.H8, V2.H8
	VADD V7.H8, V3.H8, V3.H8

	SUBS $1, R3, R3
	BNE  loop

	VST1 [V0.H8, V1.H8, V2.H8, V3.H8], (R0)
	MOVW R4, ret+40(FP)
	RET

// func minMaskedDiff(a, b, mask *[PairCostLanes]int16) int16
TEXT ·minMaskedDiff(SB), NOSPLIT, $0-26
	MOVD   a+0(FP), R0
	MOVD   b+8(FP), R1
	MOVD   mask+16(FP), R2
	VLD1   (R0), [V0.H8, V1.H8, V2.H8, V3.H8]
	VLD1   (R1), [V4.H8, V5.H8, V6.H8, V7.H8]
	VLD1   (R2), [V16.H8, V17.H8, V18.H8, V19.H8]
	VSUB   V4.H8, V0.H8, V0.H8
	VSUB   V5.H8, V1.H8, V1.H8
	VSUB   V6.H8, V2.H8, V2.H8
	VSUB   V7.H8, V3.H8, V3.H8
	VORR   V16.B16, V0.B16, V0.B16
	VORR   V17.B16, V1.B16, V1.B16
	VORR   V18.B16, V2.B16, V2.B16
	VORR   V19.B16, V3.B16, V3.B16
	VSMIN8H(1, 0, 0)
	VSMIN8H(3, 2, 2)
	VSMIN8H(2, 0, 0)
	VSMINV8H(0, 0)
	VMOV   V0.H[0], R0
	MOVH   R0, ret+24(FP)
	RET
