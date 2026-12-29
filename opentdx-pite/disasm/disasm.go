// Package disasm implements a 16-bit Intel 8086/8088 disassembler.
package disasm

import "fmt"

// Instruction is a decoded instruction or a single-byte DB fallback.
type Instruction struct {
	Seg    uint16
	IP     uint16
	Bytes  []byte
	Text   string // e.g. "MOV AX, 1234h" or "OUT DX, AL"
	Length int
}

var (
	reg8   = [8]string{"AL", "CL", "DL", "BL", "AH", "CH", "DH", "BH"}
	reg16  = [8]string{"AX", "CX", "DX", "BX", "SP", "BP", "SI", "DI"}
	segReg = [4]string{"ES", "CS", "SS", "DS"}
	aluOp  = [8]string{"ADD", "OR", "ADC", "SBB", "AND", "SUB", "XOR", "CMP"}
	jccOp  = [16]string{
		"JO", "JNO", "JB", "JAE", "JZ", "JNZ", "JBE", "JA",
		"JS", "JNS", "JP", "JNP", "JL", "JGE", "JLE", "JG",
	}
	shiftOp = [8]string{"ROL", "ROR", "RCL", "RCR", "SHL", "SHR", "SHL", "SAR"}
)

type decoder struct {
	mem        []byte
	pos        int
	segPrefix  string
	repPrefix  string
	lockPrefix bool
}

func (d *decoder) byte() (byte, bool) {
	if d.pos >= len(d.mem) {
		return 0, false
	}
	b := d.mem[d.pos]
	d.pos++
	return b, true
}

func (d *decoder) word() (uint16, bool) {
	lo, ok := d.byte()
	if !ok {
		return 0, false
	}
	hi, ok := d.byte()
	if !ok {
		return 0, false
	}
	return uint16(lo) | uint16(hi)<<8, true
}

// Decode decodes one 16-bit instruction starting at mem[0] (address seg:ip).
// Unknown or truncated instructions consume only their first byte and render
// it as DB XXh.
func Decode(mem []byte, seg, ip uint16) Instruction {
	if len(mem) == 0 {
		return Instruction{Seg: seg, IP: ip}
	}

	d := decoder{mem: mem}
	for d.pos < len(mem) {
		b := mem[d.pos]
		switch b {
		case 0x26:
			d.segPrefix = "ES"
			d.pos++
		case 0x2E:
			d.segPrefix = "CS"
			d.pos++
		case 0x36:
			d.segPrefix = "SS"
			d.pos++
		case 0x3E:
			d.segPrefix = "DS"
			d.pos++
		case 0xF3:
			d.repPrefix = "REP"
			d.pos++
		case 0xF2:
			d.repPrefix = "REPNE"
			d.pos++
		case 0xF0:
			d.lockPrefix = true
			d.pos++
		default:
			goto opcode
		}
	}

opcode:
	op, ok := d.byte()
	text, okText := "", false
	if ok {
		text, okText = d.decodeOp(op, ip)
	}
	if !okText {
		return Instruction{
			Seg:    seg,
			IP:     ip,
			Bytes:  []byte{mem[0]},
			Text:   fmt.Sprintf("DB %02Xh", mem[0]),
			Length: 1,
		}
	}

	n := d.pos
	out := make([]byte, n)
	copy(out, mem[:n])
	return Instruction{
		Seg:    seg,
		IP:     ip,
		Bytes:  out,
		Text:   text,
		Length: n,
	}
}

// Disassemble decodes up to maxInsts instructions starting at seg:startIP.
func Disassemble(mem []byte, seg, startIP uint16, maxInsts int) []Instruction {
	// Every instruction consumes at least one byte, so len(mem) bounds the
	// result even when the caller passes an enormous maxInsts.
	capHint := min(max(maxInsts, 0), len(mem))
	out := make([]Instruction, 0, capHint)
	for offset, count := 0, 0; offset < len(mem) && count < maxInsts; count++ {
		ip := startIP + uint16(offset)
		inst := Decode(mem[offset:], seg, ip)
		if inst.Length <= 0 {
			break
		}
		out = append(out, inst)
		offset += inst.Length
	}
	return out
}

func hex(v uint16) string { return fmt.Sprintf("%Xh", v) }
func hex8(v byte) string  { return fmt.Sprintf("%Xh", v) }
func addr4(v uint16) string {
	return fmt.Sprintf("%04Xh", v)
}

func segText(prefix, memText string) string {
	if prefix == "" {
		return memText
	}
	return prefix + ":" + memText
}

type modRM struct {
	mod  byte
	reg  byte
	rm   byte
	text string
	mem  bool
}

func (d *decoder) modrm() (modRM, bool) {
	b, ok := d.byte()
	if !ok {
		return modRM{}, false
	}
	m := modRM{mod: b >> 6, reg: (b >> 3) & 7, rm: b & 7}
	if m.mod == 3 {
		m.text = reg16[m.rm]
		return m, true
	}
	m.mem = true

	baseNames := [8]string{"BX+SI", "BX+DI", "BP+SI", "BP+DI", "SI", "DI", "BP", "BX"}
	expr := ""
	if m.mod == 0 && m.rm == 6 {
		disp, ok := d.word()
		if !ok {
			return modRM{}, false
		}
		expr = fmt.Sprintf("%Xh", disp)
	} else {
		expr = baseNames[m.rm]
		switch m.mod {
		case 1:
			v, ok := d.byte()
			if !ok {
				return modRM{}, false
			}
			signed := int(int8(v))
			if signed < 0 {
				expr += fmt.Sprintf("-%Xh", -signed)
			} else if signed > 0 {
				expr += fmt.Sprintf("+%Xh", signed)
			}
		case 2:
			disp, ok := d.word()
			if !ok {
				return modRM{}, false
			}
			expr += fmt.Sprintf("+%04Xh", disp)
		}
	}
	m.text = segText(d.segPrefix, "["+expr+"]")
	return m, true
}

// operand formats a ModRM operand. ptr controls BYTE PTR/WORD PTR on memory
// operands whose width is not already clear from another operand.
func (m modRM) operand(word bool, ptr bool) string {
	if !m.mem {
		if word {
			return reg16[m.rm]
		}
		return reg8[m.rm]
	}
	if !ptr {
		return m.text
	}
	if word {
		return "WORD PTR " + m.text
	}
	return "BYTE PTR " + m.text
}

func lockText(d *decoder, text string) string {
	if d.lockPrefix {
		return "LOCK " + text
	}
	return text
}

func (d *decoder) decodeOp(op byte, ip uint16) (string, bool) {
	// Arithmetic ALU block: ADD, OR, ADC, SBB, AND, SUB, XOR, CMP.
	if op < 0x40 && (op&7) <= 5 {
		mn := aluOp[(op>>3)&7]
		switch op & 7 {
		case 0, 1:
			m, ok := d.modrm()
			if !ok {
				return "", false
			}
			word := op&1 != 0
			return lockText(d, mn) + " " + m.operand(word, false) + ", " + regName(word, m.reg), true
		case 2, 3:
			m, ok := d.modrm()
			if !ok {
				return "", false
			}
			word := op&1 != 0
			return lockText(d, mn) + " " + regName(word, m.reg) + ", " + m.operand(word, false), true
		case 4, 5:
			if op&1 == 0 {
				v, ok := d.byte()
				if !ok {
					return "", false
				}
				return mn + " AL, " + hex8(v), true
			}
			v, ok := d.word()
			if !ok {
				return "", false
			}
			return mn + " AX, " + hex(v), true
		}
	}

	switch op {
	case 0x06, 0x0E, 0x16, 0x1E:
		return "PUSH " + segReg[op>>3&3], true
	case 0x07, 0x17, 0x1F:
		return "POP " + segReg[op>>3&3], true
	case 0x27:
		return "DAA", true
	case 0x2F:
		return "DAS", true
	case 0x37:
		return "AAA", true
	case 0x3F:
		return "AAS", true
	}

	if op >= 0x40 && op <= 0x4F {
		mn := "INC"
		if op >= 0x48 {
			mn = "DEC"
		}
		return mn + " " + reg16[op&7], true
	}
	if op >= 0x50 && op <= 0x57 {
		return "PUSH " + reg16[op&7], true
	}
	if op >= 0x58 && op <= 0x5F {
		return "POP " + reg16[op&7], true
	}
	if op >= 0x70 && op <= 0x7F {
		rel, ok := d.byte()
		if !ok {
			return "", false
		}
		target := uint16(int32(ip) + int32(d.pos) + int32(int8(rel)))
		return jccOp[op&15] + " " + addr4(target), true
	}
	if op >= 0xB0 && op <= 0xB7 {
		v, ok := d.byte()
		if !ok {
			return "", false
		}
		return "MOV " + reg8[op&7] + ", " + hex8(v), true
	}
	if op >= 0xB8 && op <= 0xBF {
		v, ok := d.word()
		if !ok {
			return "", false
		}
		return "MOV " + reg16[op&7] + ", " + hex(v), true
	}
	if op >= 0x91 && op <= 0x97 {
		return "XCHG AX, " + reg16[op&7], true
	}
	if op >= 0xD8 && op <= 0xDF {
		// 8087 ESC opcodes are outside the integer 8086/8088 instruction set.
		return "", false
	}

	switch op {
	case 0x80, 0x81, 0x83:
		m, ok := d.modrm()
		if !ok {
			return "", false
		}
		mn := aluOp[m.reg]
		if op == 0x81 {
			v, ok := d.word()
			if !ok {
				return "", false
			}
			return lockText(d, mn) + " " + m.operand(true, true) + ", " + hex(v), true
		}
		v, ok := d.byte()
		if !ok {
			return "", false
		}
		return lockText(d, mn) + " " + m.operand(op != 0x80, true) + ", " + hex8(v), true

	case 0x84, 0x85:
		m, ok := d.modrm()
		if !ok {
			return "", false
		}
		w := op == 0x85
		return "TEST " + m.operand(w, false) + ", " + regName(w, m.reg), true

	case 0x86, 0x87:
		m, ok := d.modrm()
		if !ok {
			return "", false
		}
		w := op == 0x87
		return "XCHG " + m.operand(w, false) + ", " + regName(w, m.reg), true

	case 0x88, 0x89:
		m, ok := d.modrm()
		if !ok {
			return "", false
		}
		w := op == 0x89
		return "MOV " + m.operand(w, false) + ", " + regName(w, m.reg), true

	case 0x8A, 0x8B:
		m, ok := d.modrm()
		if !ok {
			return "", false
		}
		w := op == 0x8B
		return "MOV " + regName(w, m.reg) + ", " + m.operand(w, false), true

	case 0x8C, 0x8E:
		m, ok := d.modrm()
		if !ok || m.reg >= 4 {
			return "", false
		}
		if op == 0x8C {
			return "MOV " + m.operand(true, false) + ", " + segReg[m.reg], true
		}
		return "MOV " + segReg[m.reg] + ", " + m.operand(true, false), true

	case 0x8D, 0xC4, 0xC5:
		m, ok := d.modrm()
		if !ok || m.mod == 3 {
			return "", false
		}
		mn := "LEA"
		if op == 0xC4 {
			mn = "LES"
		} else if op == 0xC5 {
			mn = "LDS"
		}
		return mn + " " + reg16[m.reg] + ", " + m.text, true

	case 0x8F:
		m, ok := d.modrm()
		if !ok || m.reg != 0 {
			return "", false
		}
		return "POP " + m.operand(true, true), true

	case 0x90:
		return "NOP", true
	case 0x98:
		return "CBW", true
	case 0x99:
		return "CWD", true
	case 0x9A:
		off, ok := d.word()
		if !ok {
			return "", false
		}
		seg, ok := d.word()
		if !ok {
			return "", false
		}
		return "CALL " + farText(seg, off), true
	case 0x9B:
		return "WAIT", true
	case 0x9C:
		return "PUSHF", true
	case 0x9D:
		return "POPF", true
	case 0x9E:
		return "SAHF", true
	case 0x9F:
		return "LAHF", true

	case 0xA0, 0xA1, 0xA2, 0xA3:
		off, ok := d.word()
		if !ok {
			return "", false
		}
		mem := segText(d.segPrefix, "["+hex(off)+"]")
		switch op {
		case 0xA0:
			return "MOV AL, " + mem, true
		case 0xA1:
			return "MOV AX, " + mem, true
		case 0xA2:
			return "MOV " + mem + ", AL", true
		case 0xA3:
			return "MOV " + mem + ", AX", true
		}

	case 0xA4, 0xA5, 0xA6, 0xA7:
		return d.stringText(op), true
	case 0xA8:
		v, ok := d.byte()
		if !ok {
			return "", false
		}
		return "TEST AL, " + hex8(v), true
	case 0xA9:
		v, ok := d.word()
		if !ok {
			return "", false
		}
		return "TEST AX, " + hex(v), true
	case 0xAA, 0xAB, 0xAC, 0xAD, 0xAE, 0xAF:
		return d.stringText(op), true

	case 0xC2, 0xC3:
		if op == 0xC3 {
			return "RET", true
		}
		v, ok := d.word()
		if !ok {
			return "", false
		}
		return "RET " + hex(v), true
	case 0xCA, 0xCB:
		if op == 0xCB {
			return "RETF", true
		}
		v, ok := d.word()
		if !ok {
			return "", false
		}
		return "RETF " + hex(v), true

	case 0xC6, 0xC7:
		m, ok := d.modrm()
		if !ok || m.reg != 0 {
			return "", false
		}
		w := op == 0xC7
		if w {
			v, ok := d.word()
			if !ok {
				return "", false
			}
			return "MOV " + m.operand(true, true) + ", " + hex(v), true
		}
		v, ok := d.byte()
		if !ok {
			return "", false
		}
		return "MOV " + m.operand(false, true) + ", " + hex8(v), true

	case 0xCC:
		return "INT 3", true
	case 0xCD:
		v, ok := d.byte()
		if !ok {
			return "", false
		}
		return "INT " + hex8(v), true
	case 0xCE:
		return "INTO", true
	case 0xCF:
		return "IRET", true

	case 0xD0, 0xD1, 0xD2, 0xD3:
		m, ok := d.modrm()
		if !ok {
			return "", false
		}
		w := op == 0xD1 || op == 0xD3
		count := "1"
		if op == 0xD2 || op == 0xD3 {
			count = "CL"
		}
		return lockText(d, shiftOp[m.reg]) + " " + m.operand(w, true) + ", " + count, true

	case 0xD4:
		v, ok := d.byte()
		if !ok {
			return "", false
		}
		if v == 0x0A {
			return "AAM", true
		}
		return "AAM " + hex8(v), true
	case 0xD5:
		v, ok := d.byte()
		if !ok {
			return "", false
		}
		if v == 0x0A {
			return "AAD", true
		}
		return "AAD " + hex8(v), true
	case 0xD7:
		return "XLAT", true

	case 0xE0, 0xE1, 0xE2, 0xE3:
		rel, ok := d.byte()
		if !ok {
			return "", false
		}
		mn := [4]string{"LOOPNE", "LOOPE", "LOOP", "JCXZ"}[op-0xE0]
		target := uint16(int32(ip) + int32(d.pos) + int32(int8(rel)))
		return mn + " " + addr4(target), true

	case 0xE4, 0xE5, 0xE6, 0xE7:
		port, ok := d.byte()
		if !ok {
			return "", false
		}
		isOut := op&2 != 0
		acc := "AL"
		if op&1 != 0 {
			acc = "AX"
		}
		if isOut {
			return "OUT " + hex8(port) + ", " + acc, true
		}
		return "IN " + acc + ", " + hex8(port), true

	case 0xE8:
		rel, ok := d.word()
		if !ok {
			return "", false
		}
		target := uint16(int32(ip) + int32(d.pos) + int32(int16(rel)))
		return "CALL " + addr4(target), true
	case 0xE9:
		rel, ok := d.word()
		if !ok {
			return "", false
		}
		target := uint16(int32(ip) + int32(d.pos) + int32(int16(rel)))
		return "JMP " + addr4(target), true
	case 0xEA:
		off, ok := d.word()
		if !ok {
			return "", false
		}
		seg, ok := d.word()
		if !ok {
			return "", false
		}
		return "JMP " + farText(seg, off), true

	case 0xEB:
		rel, ok := d.byte()
		if !ok {
			return "", false
		}
		target := uint16(int32(ip) + int32(d.pos) + int32(int8(rel)))
		return "JMP " + addr4(target), true

	case 0xEC, 0xED, 0xEE, 0xEF:
		acc := "AL"
		if op&1 != 0 {
			acc = "AX"
		}
		if op&2 != 0 {
			return "OUT DX, " + acc, true
		}
		return "IN " + acc + ", DX", true

	case 0xF4:
		return "HLT", true
	case 0xF5:
		return "CMC", true
	case 0xF6, 0xF7:
		return d.f6f7(op)
	case 0xF8:
		return "CLC", true
	case 0xF9:
		return "STC", true
	case 0xFA:
		return "CLI", true
	case 0xFB:
		return "STI", true
	case 0xFC:
		return "CLD", true
	case 0xFD:
		return "STD", true

	case 0xFE:
		m, ok := d.modrm()
		if !ok || m.reg > 1 {
			return "", false
		}
		mn := "INC"
		if m.reg == 1 {
			mn = "DEC"
		}
		return lockText(d, mn) + " " + m.operand(false, true), true

	case 0xFF:
		return d.ff()
	}

	return "", false
}

func regName(word bool, r byte) string {
	if word {
		return reg16[r&7]
	}
	return reg8[r&7]
}

func farText(seg, off uint16) string {
	return fmt.Sprintf("%04Xh:%04Xh", seg, off)
}

func (d *decoder) stringText(op byte) string {
	mn := ""
	switch op {
	case 0xA4:
		mn = "MOVSB"
	case 0xA5:
		mn = "MOVSW"
	case 0xA6:
		mn = "CMPSB"
	case 0xA7:
		mn = "CMPSW"
	case 0xAA:
		mn = "STOSB"
	case 0xAB:
		mn = "STOSW"
	case 0xAC:
		mn = "LODSB"
	case 0xAD:
		mn = "LODSW"
	case 0xAE:
		mn = "SCASB"
	case 0xAF:
		mn = "SCASW"
	}
	if d.repPrefix != "" {
		mn = d.repPrefix + " " + mn
	}
	return mn
}

func (d *decoder) f6f7(op byte) (string, bool) {
	m, ok := d.modrm()
	if !ok {
		return "", false
	}
	w := op == 0xF7
	switch m.reg {
	case 0:
		if w {
			v, ok := d.word()
			if !ok {
				return "", false
			}
			return "TEST " + m.operand(true, true) + ", " + hex(v), true
		}
		v, ok := d.byte()
		if !ok {
			return "", false
		}
		return "TEST " + m.operand(false, true) + ", " + hex8(v), true
	case 2:
		return lockText(d, "NOT") + " " + m.operand(w, true), true
	case 3:
		return lockText(d, "NEG") + " " + m.operand(w, true), true
	case 4:
		return "MUL " + m.operand(w, true), true
	case 5:
		return "IMUL " + m.operand(w, true), true
	case 6:
		return "DIV " + m.operand(w, true), true
	case 7:
		return "IDIV " + m.operand(w, true), true
	}
	return "", false
}

func (d *decoder) ff() (string, bool) {
	m, ok := d.modrm()
	if !ok {
		return "", false
	}
	switch m.reg {
	case 0:
		return lockText(d, "INC") + " " + m.operand(true, true), true
	case 1:
		return lockText(d, "DEC") + " " + m.operand(true, true), true
	case 2:
		return "CALL " + m.operand(true, true), true
	case 3:
		if m.mod == 3 {
			return "", false
		}
		return "CALL DWORD PTR " + m.text, true
	case 4:
		return "JMP " + m.operand(true, true), true
	case 5:
		if m.mod == 3 {
			return "", false
		}
		return "JMP DWORD PTR " + m.text, true
	case 6:
		return "PUSH " + m.operand(true, true), true
	}
	return "", false
}
