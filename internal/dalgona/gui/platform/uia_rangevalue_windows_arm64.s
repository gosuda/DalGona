#include "textflag.h"

TEXT ·uiaRangeSetValueEntry(SB), NOSPLIT|NOFRAME, $0-0
	FMOVD F0, R1
	MOVD $·uiaRangeValueCallback(SB), R16
	MOVD (R16), R16
	JMP (R16)

TEXT ·uiaRangeValueThunk(SB), NOSPLIT, $0-8
	MOVD $·uiaRangeSetValueEntry(SB), R0
	MOVD R0, setValue+0(FP)
	RET
