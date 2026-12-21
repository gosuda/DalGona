#include "textflag.h"

TEXT ·uiaRangeSetValueEntry(SB), NOSPLIT|NOFRAME, $0-0
	MOVQ X1, DX
	MOVQ ·uiaRangeValueCallback(SB), AX
	JMP AX

TEXT ·uiaRangeValueThunk(SB), NOSPLIT, $0-8
	MOVQ $·uiaRangeSetValueEntry(SB), AX
	MOVQ AX, setValue+0(FP)
	RET
