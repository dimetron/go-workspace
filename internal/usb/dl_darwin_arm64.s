#include "textflag.h"

TEXT ·dlopenTrampoline(SB),NOSPLIT,$0-0
	JMP	libc_dlopen(SB)

TEXT ·addrOfDlopen(SB),NOSPLIT,$0-8
	MOVD	$·dlopenTrampoline(SB), R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·dlsymTrampoline(SB),NOSPLIT,$0-0
	JMP	libc_dlsym(SB)

TEXT ·addrOfDlsym(SB),NOSPLIT,$0-8
	MOVD	$·dlsymTrampoline(SB), R0
	MOVD	R0, ret+0(FP)
	RET
