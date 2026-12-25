#include "textflag.h"

// func Entry() int
TEXT ·Entry(SB), $8-8
	CALL ·value(SB)
	MOVQ 0(SP), AX
	MOVQ AX, ret+0(FP)
	RET
