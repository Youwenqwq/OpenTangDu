package disasm

import (
	"bytes"
	"fmt"
	"testing"
)

func TestDecodeExamplesAndMetadata(t *testing.T) {
	cases := []struct {
		name string
		code []byte
		text string
	}{
		{"mov immediate", []byte{0xB8, 0x34, 0x12}, "MOV AX, 1234h"},
		{"out dx", []byte{0xEE}, "OUT DX, AL"},
		{"int 21h", []byte{0xCD, 0x21}, "INT 21h"},
		{"jz", []byte{0x74, 0x0B}, "JZ 0017h"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code := append(append([]byte(nil), tc.code...), 0x90, 0x90)
			got := Decode(code, 0x1234, 0x000A)
			if got.Seg != 0x1234 || got.IP != 0x000A {
				t.Fatalf("Seg:IP = %04X:%04X, want 1234:000A", got.Seg, got.IP)
			}
			if got.Text != tc.text || got.Length != len(tc.code) {
				t.Fatalf("Decode(% X) = %q len %d, want %q len %d", code, got.Text, got.Length, tc.text, len(tc.code))
			}
			if !bytes.Equal(got.Bytes, tc.code) {
				t.Fatalf("Bytes = % X, want % X", got.Bytes, tc.code)
			}
			got.Bytes[0] ^= 0xFF
			if code[0] == got.Bytes[0] {
				t.Fatal("Instruction.Bytes aliases the input slice")
			}
		})
	}
}

func TestModRM16AddressingModes(t *testing.T) {
	bases := []string{"BX+SI", "BX+DI", "BP+SI", "BP+DI", "SI", "DI", "BP", "BX"}
	for rm := range 8 {
		// mod=00, except rm=6 which is direct disp16.
		code := []byte{0x8B, byte(rm), 0x34, 0x12}
		wantMem := "[" + bases[rm] + "]"
		want := "MOV AX, " + wantMem
		if rm == 6 {
			want = "MOV AX, [1234h]"
		} else {
			code = code[:2]
		}
		checkDecode(t, code, want)

		// mod=01 disp8 (positive and negative).
		checkDecode(t, []byte{0x8B, byte(0x40 | rm), 0x12}, fmt.Sprintf("MOV AX, [%s+12h]", bases[rm]))
		checkDecode(t, []byte{0x8B, byte(0x40 | rm), 0x80}, fmt.Sprintf("MOV AX, [%s-80h]", bases[rm]))

		// mod=10 disp16 (low byte first).
		checkDecode(t, []byte{0x8B, byte(0x80 | rm), 0x78, 0x56}, fmt.Sprintf("MOV AX, [%s+5678h]", bases[rm]))

		// mod=11 register direct.
		checkDecode(t, []byte{0x8B, byte(0xC0 | rm)}, "MOV AX, "+[]string{"AX", "CX", "DX", "BX", "SP", "BP", "SI", "DI"}[rm])
	}

	// Zero displacements remain valid and explicit in length.
	got := Decode([]byte{0x8B, 0x46, 0x00}, 0, 0)
	if got.Text != "MOV AX, [BP]" || got.Length != 3 {
		t.Fatalf("zero disp8 = %q len %d", got.Text, got.Length)
	}
}

func TestSegmentOverridePrefixes(t *testing.T) {
	for _, tc := range []struct {
		prefix byte
		seg    string
	}{
		{0x26, "ES"}, {0x2E, "CS"}, {0x36, "SS"}, {0x3E, "DS"},
	} {
		checkDecode(t, []byte{tc.prefix, 0x8B, 0x41, 0xFE}, "MOV AX, "+tc.seg+":[BX+DI-2h]")
		checkDecode(t, []byte{tc.prefix, 0xA1, 0x00, 0x20}, "MOV AX, "+tc.seg+":[2000h]")
	}
	checkDecode(t, []byte{0x26, 0x2E, 0x8B, 0x07}, "MOV AX, CS:[BX]")
	checkDecode(t, []byte{0x3E, 0x26, 0x89, 0x07}, "MOV ES:[BX], AX")
	checkDecode(t, []byte{0x26, 0xA3, 0x10, 0x00}, "MOV ES:[10h], AX")
}

func TestDataTransferInstructions(t *testing.T) {
	cases := []struct {
		code []byte
		text string
	}{
		{[]byte{0x88, 0xC3}, "MOV BL, AL"},
		{[]byte{0x89, 0xD8}, "MOV AX, BX"},
		{[]byte{0x8A, 0x45, 0x05}, "MOV AL, [DI+5h]"},
		{[]byte{0x8B, 0xD9}, "MOV BX, CX"},
		{[]byte{0xB0, 0x41}, "MOV AL, 41h"},
		{[]byte{0xB7, 0xFF}, "MOV BH, FFh"},
		{[]byte{0xBF, 0x00, 0x10}, "MOV DI, 1000h"},
		{[]byte{0xC6, 0x06, 0x00, 0x20, 0x55}, "MOV BYTE PTR [2000h], 55h"},
		{[]byte{0xC7, 0x46, 0xFC, 0x34, 0x12}, "MOV WORD PTR [BP-4h], 1234h"},
		{[]byte{0x8C, 0xD8}, "MOV AX, DS"},
		{[]byte{0x8C, 0x08}, "MOV [BX+SI], CS"},
		{[]byte{0x8E, 0xD8}, "MOV DS, AX"},
		{[]byte{0x8E, 0x46, 0x10}, "MOV ES, [BP+10h]"},
		{[]byte{0xA0, 0x34, 0x12}, "MOV AL, [1234h]"},
		{[]byte{0xA1, 0x00, 0x10}, "MOV AX, [1000h]"},
		{[]byte{0xA2, 0x34, 0x12}, "MOV [1234h], AL"},
		{[]byte{0xA3, 0x00, 0x10}, "MOV [1000h], AX"},

		{[]byte{0x06}, "PUSH ES"},
		{[]byte{0x0E}, "PUSH CS"},
		{[]byte{0x16}, "PUSH SS"},
		{[]byte{0x1E}, "PUSH DS"},
		{[]byte{0x07}, "POP ES"},
		{[]byte{0x17}, "POP SS"},
		{[]byte{0x1F}, "POP DS"},
		{[]byte{0x50}, "PUSH AX"},
		{[]byte{0x57}, "PUSH DI"},
		{[]byte{0x58}, "POP AX"},
		{[]byte{0x5F}, "POP DI"},
		{[]byte{0xFF, 0x76, 0xFE}, "PUSH WORD PTR [BP-2h]"},
		{[]byte{0x8F, 0x07}, "POP WORD PTR [BX]"},

		{[]byte{0x86, 0xC4}, "XCHG AH, AL"},
		{[]byte{0x87, 0x5E, 0x04}, "XCHG [BP+4h], BX"},
		{[]byte{0x90}, "NOP"},
		{[]byte{0x91}, "XCHG AX, CX"},
		{[]byte{0x97}, "XCHG AX, DI"},
		{[]byte{0x8D, 0x47, 0x10}, "LEA AX, [BX+10h]"},
		{[]byte{0x8D, 0x2F}, "LEA BP, [BX]"},
		{[]byte{0xC4, 0x47, 0x04}, "LES AX, [BX+4h]"},
		{[]byte{0xC5, 0x5E, 0x06}, "LDS BX, [BP+6h]"},

		{[]byte{0xE4, 0x60}, "IN AL, 60h"},
		{[]byte{0xE5, 0x64}, "IN AX, 64h"},
		{[]byte{0xEC}, "IN AL, DX"},
		{[]byte{0xED}, "IN AX, DX"},
		{[]byte{0xE6, 0x61}, "OUT 61h, AL"},
		{[]byte{0xE7, 0x43}, "OUT 43h, AX"},
		{[]byte{0xEE}, "OUT DX, AL"},
		{[]byte{0xEF}, "OUT DX, AX"},
		{[]byte{0xD7}, "XLAT"},
		{[]byte{0x9E}, "SAHF"},
		{[]byte{0x9F}, "LAHF"},
		{[]byte{0x9C}, "PUSHF"},
		{[]byte{0x9D}, "POPF"},
	}
	runTable(t, cases)
}

func TestArithmeticAndLogicInstructions(t *testing.T) {
	mnemonics := []string{"ADD", "OR", "ADC", "SBB", "AND", "SUB", "XOR", "CMP"}
	for i, mn := range mnemonics {
		base := byte(i << 3)
		checkDecode(t, []byte{base | 0x00, 0xC3}, mn+" BL, AL")
		checkDecode(t, []byte{base | 0x01, 0xD8}, mn+" AX, BX")
		checkDecode(t, []byte{base | 0x02, 0xC1}, mn+" AL, CL")
		checkDecode(t, []byte{base | 0x03, 0xD9}, mn+" BX, CX")
		checkDecode(t, []byte{base | 0x04, 0x12}, mn+" AL, 12h")
		checkDecode(t, []byte{base | 0x05, 0x34, 0x12}, mn+" AX, 1234h")
	}
	// Group 80/81/83, both register and memory forms.
	groupWant8 := []string{"ADD", "OR", "ADC", "SBB", "AND", "SUB", "XOR", "CMP"}
	for reg, mn := range groupWant8 {
		modrm := byte(0xC0 | reg<<3 | 3) // BL
		checkDecode(t, []byte{0x80, modrm, 0x40}, mn+" BL, 40h")
		memModRM := byte(0x00 | reg<<3 | 7) // [BX]
		checkDecode(t, []byte{0x80, memModRM, 0x80}, mn+" BYTE PTR [BX], 80h")
		modrm16 := byte(0xC0 | reg<<3 | 6) // SI
		checkDecode(t, []byte{0x81, modrm16, 0x34, 0x12}, mn+" SI, 1234h")
		mem16 := byte(0x40 | reg<<3 | 0) // [BX+SI+disp8]
		checkDecode(t, []byte{0x81, mem16, 0x02, 0x01, 0x00}, mn+" WORD PTR [BX+SI+2h], 1h")
		checkDecode(t, []byte{0x83, modrm16, 0x08}, mn+" SI, 8h")
	}

	cases := []struct {
		code []byte
		text string
	}{
		{[]byte{0x40}, "INC AX"},
		{[]byte{0x47}, "INC DI"},
		{[]byte{0x48}, "DEC AX"},
		{[]byte{0x4F}, "DEC DI"},
		{[]byte{0xFE, 0xC0}, "INC AL"},
		{[]byte{0xFE, 0xC8}, "DEC AL"},
		{[]byte{0xFE, 0x47, 0x01}, "INC BYTE PTR [BX+1h]"},
		{[]byte{0xFF, 0xC0}, "INC AX"},
		{[]byte{0xFF, 0xC8}, "DEC AX"},
		{[]byte{0xFF, 0x06, 0x00, 0x30}, "INC WORD PTR [3000h]"},
		{[]byte{0xFF, 0x0E, 0x00, 0x30}, "DEC WORD PTR [3000h]"},
		{[]byte{0x84, 0xC8}, "TEST AL, CL"},
		{[]byte{0x85, 0xD8}, "TEST AX, BX"},
		{[]byte{0xA8, 0x80}, "TEST AL, 80h"},
		{[]byte{0xA9, 0xFF, 0x00}, "TEST AX, FFh"},
		{[]byte{0xF6, 0xC0, 0x01}, "TEST AL, 1h"},
		{[]byte{0xF7, 0xC2, 0x34, 0x12}, "TEST DX, 1234h"},
		{[]byte{0xF6, 0xD0}, "NOT AL"},
		{[]byte{0xF6, 0xD8}, "NEG AL"},
		{[]byte{0xF6, 0xE0}, "MUL AL"},
		{[]byte{0xF6, 0xE8}, "IMUL AL"},
		{[]byte{0xF6, 0xF0}, "DIV AL"},
		{[]byte{0xF6, 0xF8}, "IDIV AL"},
		{[]byte{0xF7, 0x10}, "NOT WORD PTR [BX+SI]"},
		{[]byte{0xF7, 0x1B}, "NEG WORD PTR [BP+DI]"},
		{[]byte{0xF7, 0x24}, "MUL WORD PTR [SI]"},
		{[]byte{0xF7, 0x2C}, "IMUL WORD PTR [SI]"},
		{[]byte{0xF7, 0x34}, "DIV WORD PTR [SI]"},
		{[]byte{0xF7, 0x3C}, "IDIV WORD PTR [SI]"},
		{[]byte{0x98}, "CBW"},
		{[]byte{0x99}, "CWD"},
		{[]byte{0x27}, "DAA"},
		{[]byte{0x2F}, "DAS"},
		{[]byte{0x37}, "AAA"},
		{[]byte{0x3F}, "AAS"},
	}
	runTable(t, cases)
}

func TestShiftsAndRotates(t *testing.T) {
	mn := []string{"ROL", "ROR", "RCL", "RCR", "SHL", "SHR", "SHL", "SAR"}
	for reg := range 8 {
		mod8 := byte(0xC0 | reg<<3 | 1)  // CL
		mod16 := byte(0xC0 | reg<<3 | 3) // BX
		checkDecode(t, []byte{0xD0, mod8}, mn[reg]+" CL, 1")
		checkDecode(t, []byte{0xD1, mod16}, mn[reg]+" BX, 1")
		checkDecode(t, []byte{0xD2, mod8}, mn[reg]+" CL, CL")
		checkDecode(t, []byte{0xD3, mod16}, mn[reg]+" BX, CL")
	}
	checkDecode(t, []byte{0xD1, 0x67, 0x10}, "SHL WORD PTR [BX+10h], 1")
	checkDecode(t, []byte{0xD2, 0x07}, "ROL BYTE PTR [BX], CL")
}

func TestControlFlowInstructions(t *testing.T) {
	cases := []struct {
		code []byte
		ip   uint16
		text string
	}{
		{[]byte{0xEB, 0x10}, 0x0100, "JMP 0112h"},
		{[]byte{0xEB, 0xFE}, 0x0200, "JMP 0200h"},
		{[]byte{0xEB, 0x05}, 0xFFFC, "JMP 0003h"},
		{[]byte{0xE9, 0x34, 0x12}, 0x1000, "JMP 2237h"},
		{[]byte{0xE9, 0xFA, 0xFF}, 0x1000, "JMP 0FFDh"},
		{[]byte{0xEA, 0x34, 0x12, 0x78, 0x56}, 0, "JMP 5678h:1234h"},
		{[]byte{0xFF, 0xE0}, 0, "JMP AX"},
		{[]byte{0xFF, 0x67, 0x04}, 0, "JMP WORD PTR [BX+4h]"},
		{[]byte{0xFF, 0x2F}, 0, "JMP DWORD PTR [BX]"},
		{[]byte{0xFF, 0x6F, 0x10}, 0, "JMP DWORD PTR [BX+10h]"},

		{[]byte{0xE8, 0x00, 0x01}, 0x1000, "CALL 1103h"},
		{[]byte{0xE8, 0xFD, 0xFF}, 0x1000, "CALL 1000h"},
		{[]byte{0x9A, 0x00, 0x20, 0x00, 0xF0}, 0, "CALL F000h:2000h"},
		{[]byte{0xFF, 0xD0}, 0, "CALL AX"},
		{[]byte{0xFF, 0x54, 0x02}, 0, "CALL WORD PTR [SI+2h]"},
		{[]byte{0xFF, 0x1C}, 0, "CALL DWORD PTR [SI]"},
		{[]byte{0xFF, 0x5C, 0x04}, 0, "CALL DWORD PTR [SI+4h]"},

		{[]byte{0xC3}, 0, "RET"},
		{[]byte{0xC2, 0x04, 0x00}, 0, "RET 4h"},
		{[]byte{0xCB}, 0, "RETF"},
		{[]byte{0xCA, 0x06, 0x00}, 0, "RETF 6h"},
		{[]byte{0xE0, 0x05}, 0x0100, "LOOPNE 0107h"},
		{[]byte{0xE1, 0x05}, 0x0100, "LOOPE 0107h"},
		{[]byte{0xE2, 0xF8}, 0x0100, "LOOP 00FAh"},
		{[]byte{0xE3, 0x7F}, 0x0100, "JCXZ 0181h"},
		{[]byte{0xCC}, 0, "INT 3"},
		{[]byte{0xCD, 0x10}, 0, "INT 10h"},
		{[]byte{0xCE}, 0, "INTO"},
		{[]byte{0xCF}, 0, "IRET"},
	}
	for _, tc := range cases {
		got := Decode(tc.code, 0x2000, tc.ip)
		if got.Text != tc.text || got.Length != len(tc.code) {
			t.Errorf("Decode(% X @ %04X) = %q (len %d), want %q (len %d)", tc.code, tc.ip, got.Text, got.Length, tc.text, len(tc.code))
		}
	}
}

func TestAllConditionalJumps(t *testing.T) {
	mn := []string{"JO", "JNO", "JB", "JAE", "JZ", "JNZ", "JBE", "JA", "JS", "JNS", "JP", "JNP", "JL", "JGE", "JLE", "JG"}
	for i, wantMn := range mn {
		code := []byte{byte(0x70 + i), 0x0A}
		got := Decode(code, 0, 0x0010)
		want := fmt.Sprintf("%s 001Ch", wantMn)
		if got.Text != want || got.Length != 2 {
			t.Errorf("opcode %02Xh = %q, want %q", code[0], got.Text, want)
		}
	}
	// Example from the API contract: target is exactly four hex digits.
	checkDecodeAt(t, []byte{0x74, 0x16}, 0x0002, "JZ 001Ah")
	checkDecodeAt(t, []byte{0x75, 0xFE}, 0x0000, "JNZ 0000h")
}

func TestStringsFlagsAndPrefixes(t *testing.T) {
	cases := []struct {
		code []byte
		text string
	}{
		{[]byte{0xA4}, "MOVSB"},
		{[]byte{0xA5}, "MOVSW"},
		{[]byte{0xA6}, "CMPSB"},
		{[]byte{0xA7}, "CMPSW"},
		{[]byte{0xAA}, "STOSB"},
		{[]byte{0xAB}, "STOSW"},
		{[]byte{0xAC}, "LODSB"},
		{[]byte{0xAD}, "LODSW"},
		{[]byte{0xAE}, "SCASB"},
		{[]byte{0xAF}, "SCASW"},
		{[]byte{0xF3, 0xA4}, "REP MOVSB"},
		{[]byte{0xF3, 0xA5}, "REP MOVSW"},
		{[]byte{0xF3, 0xA6}, "REP CMPSB"},
		{[]byte{0xF3, 0xA7}, "REP CMPSW"},
		{[]byte{0xF2, 0xA6}, "REPNE CMPSB"},
		{[]byte{0xF2, 0xA7}, "REPNE CMPSW"},
		{[]byte{0xF2, 0xAE}, "REPNE SCASB"},
		{[]byte{0xF2, 0xAF}, "REPNE SCASW"},
		{[]byte{0xF3, 0xAB}, "REP STOSW"},
		{[]byte{0xF3, 0xAC}, "REP LODSB"},
		{[]byte{0xF8}, "CLC"},
		{[]byte{0xF9}, "STC"},
		{[]byte{0xFA}, "CLI"},
		{[]byte{0xFB}, "STI"},
		{[]byte{0xFC}, "CLD"},
		{[]byte{0xFD}, "STD"},
		{[]byte{0xF5}, "CMC"},
		{[]byte{0x90}, "NOP"},
		{[]byte{0xF4}, "HLT"},
		{[]byte{0x9B}, "WAIT"},
		{[]byte{0xD4, 0x0A}, "AAM"},
		{[]byte{0xD5, 0x0A}, "AAD"},
		{[]byte{0xF0, 0x01, 0x07}, "LOCK ADD [BX], AX"},
	}
	runTable(t, cases)
}

func TestUnknownAndTruncatedInstructions(t *testing.T) {
	unknown := [][]byte{
		{0x62}, {0x68, 0x00}, {0xC0, 0xC0, 1}, {0xC1, 0xC0, 1},
		{0xD8, 0xC0}, {0x0F}, {0xFF, 0xF8}, {0xFE, 0xD0}, {0xC6, 0xC8, 0},
		{0x8D, 0xC0}, {0xC4, 0xC0}, {0x8C, 0xE0}, {0x8E, 0xE0},
	}
	for _, code := range unknown {
		got := Decode(code, 0x1234, 0x5678)
		wantText := fmt.Sprintf("DB %02Xh", code[0])
		if got.Text != wantText || got.Length != 1 || !bytes.Equal(got.Bytes, code[:1]) || got.Seg != 0x1234 || got.IP != 0x5678 {
			t.Errorf("unknown Decode(% X) = %+v, want %s len 1", code, got, wantText)
		}
	}

	// Every strict prefix of a valid multi-byte instruction is truncated and
	// must fall back to DB on its very first byte.
	valid := [][]byte{
		{0xB8, 0x34, 0x12}, {0x8B, 0x47, 0x10}, {0x8B, 0x87, 0x34, 0x12},
		{0x81, 0xC0, 0x34, 0x12}, {0xC6, 0x46, 0x01, 0x99}, {0xF7, 0x06, 0x00, 0x20, 0x34, 0x12},
		{0xEA, 0x34, 0x12, 0x78, 0x56}, {0x9A, 0x00, 0x00, 0x00, 0x10}, {0xE9, 0x01, 0x00},
		{0x26, 0x8B, 0x07}, {0xF3, 0xA4}, {0xF3, 0x26, 0xB8, 0x01, 0x00},
	}
	for _, code := range valid {
		for n := 1; n < len(code); n++ {
			got := Decode(code[:n], 0x100, 0x200)
			wantText := fmt.Sprintf("DB %02Xh", code[0])
			if got.Text != wantText || got.Length != 1 || len(got.Bytes) != 1 {
				t.Errorf("truncated % X (len %d) = %q len %d, want %q len 1", code[:n], n, got.Text, got.Length, wantText)
			}
		}
	}
}

func TestDisassemble(t *testing.T) {
	// Realistic 8255/8259 initialization sequence at 2000:1000.
	mem := []byte{
		0xB0, 0x80, // MOV AL, 80h
		0xE6, 0x63, // OUT 63h, AL
		0xB0, 0x36, // MOV AL, 36h
		0xE6, 0x43, // OUT 43h, AL
		0xE4, 0x60, // IN AL, 60h
		0xCD, 0x21, // INT 21h
		0xEB, 0xFE, // JMP 100Ch (self-loop)
	}
	wantTexts := []string{"MOV AL, 80h", "OUT 63h, AL", "MOV AL, 36h", "OUT 43h, AL", "IN AL, 60h", "INT 21h", "JMP 100Ch"}
	got := Disassemble(mem, 0x2000, 0x1000, 100)
	if len(got) != len(wantTexts) {
		t.Fatalf("len = %d, want %d (%v)", len(got), len(wantTexts), got)
	}
	offset := 0
	for i, inst := range got {
		if inst.Text != wantTexts[i] || inst.Seg != 0x2000 || inst.IP != uint16(0x1000+offset) || inst.Length != len(inst.Bytes) {
			t.Errorf("inst[%d] = %+v, want Text=%q Seg=2000 IP=%04X", i, inst, wantTexts[i], 0x1000+offset)
		}
		offset += inst.Length
	}

	// maxInsts bounds output, including zero and negative values.
	if got := Disassemble(mem, 0x2000, 0x1000, 2); len(got) != 2 || got[1].Text != "OUT 63h, AL" {
		t.Fatalf("maxInsts=2 gave %+v", got)
	}
	if got := Disassemble(mem, 0x2000, 0x1000, 0); len(got) != 0 {
		t.Fatalf("maxInsts=0 gave %+v", got)
	}
	if got := Disassemble(mem, 0x2000, 0x1000, -1); len(got) != 0 {
		t.Fatalf("maxInsts=-1 gave %+v", got)
	}
	if got := Disassemble(mem, 0x2000, 0x1000, int(^uint(0)>>1)); len(got) != len(wantTexts) {
		t.Fatalf("huge maxInsts gave %d instructions, want %d", len(got), len(wantTexts))
	}
	if got := Disassemble(nil, 0x2000, 0x1000, 10); len(got) != 0 {
		t.Fatalf("nil input gave %+v", got)
	}
	if got := Decode(nil, 1, 2); got.Length != 0 {
		t.Fatalf("empty Decode length = %d", got.Length)
	}

	// IP wraps modulo 64K and trailing truncated instructions still advance.
	got = Disassemble([]byte{0x90, 0xB8, 0x34}, 0x1000, 0xFFFE, 10)
	if len(got) != 3 || got[1].IP != 0xFFFF || got[2].IP != 0x0000 || got[1].Text != "DB B8h" || got[2].Text != "DB 34h" {
		t.Fatalf("IP wrap / trailing bytes = %+v", got)
	}
}

func TestExhaustiveOpcodesDoNotPanicOrStall(t *testing.T) {
	// Exercise every opcode with several ModRM values and enough trailing data.
	for op := range 256 {
		for _, modrm := range []byte{0x00, 0x05, 0x45, 0x86, 0xC0, 0xFF} {
			buf := []byte{byte(op), modrm, 0x34, 0x12, 0x56, 0x78, 0x9A, 0xBC, 0xDE, 0xF0, 0x11, 0x22}
			inst := Decode(buf, 0xABCD, 0x1234)
			if inst.Length < 1 || inst.Length > len(buf) || inst.Text == "" || inst.Seg != 0xABCD || inst.IP != 0x1234 {
				t.Fatalf("bad decode for % X: %+v", buf[:6], inst)
			}
			if !bytes.Equal(inst.Bytes, buf[:inst.Length]) {
				t.Fatalf("Bytes mismatch for % X: %+v", buf[:6], inst)
			}
		}
	}
}

func checkDecode(t *testing.T, code []byte, want string) {
	t.Helper()
	checkDecodeAt(t, code, 0x0100, want)
}

func checkDecodeAt(t *testing.T, code []byte, ip uint16, want string) {
	t.Helper()
	got := Decode(code, 0x1000, ip)
	if got.Text != want || got.Length != len(code) || !bytes.Equal(got.Bytes, code) {
		t.Errorf("Decode(% X @ %04X) = %q len %d bytes % X; want %q len %d bytes % X", code, ip, got.Text, got.Length, got.Bytes, want, len(code), code)
	}
}

func runTable(t *testing.T, cases []struct {
	code []byte
	text string
}) {
	t.Helper()
	for _, tc := range cases {
		checkDecode(t, tc.code, tc.text)
	}
}
