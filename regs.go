package main

import (
	"encoding/binary"
	"fmt"
	"strings"
)

// Regs holds the 14 16-bit 8086 CPU registers returned by the TDX-PITE monitor (\r3\r).
type Regs struct {
	CS    uint16
	IP    uint16
	DS    uint16
	AX    uint16
	Flags uint16
	ES    uint16
	SS    uint16
	BP    uint16
	SP    uint16
	SI    uint16
	DI    uint16
	BX    uint16
	CX    uint16
	DX    uint16
}

// ParseRegs28 decodes the 28-byte big-endian register block from \r3\r.
func ParseRegs28(raw []byte) (Regs, error) {
	if len(raw) < 28 {
		return Regs{}, fmt.Errorf("short register payload: got %d bytes, want 28", len(raw))
	}
	b := raw[len(raw)-28:]
	w := func(i int) uint16 { return binary.BigEndian.Uint16(b[i*2:]) }
	return Regs{
		CS:    w(0),
		IP:    w(1),
		DS:    w(2),
		AX:    w(3),
		Flags: w(4),
		ES:    w(5),
		SS:    w(6),
		BP:    w(7),
		SP:    w(8),
		SI:    w(9),
		DI:    w(10),
		BX:    w(11),
		CX:    w(12),
		DX:    w(13),
	}, nil
}

// FlagsString formats the 8086 FLAGS register into standard mnemonic tokens.
func FlagsString(f uint16) string {
	type flagBit struct {
		bit  uint16
		on   string
		off  string
	}
	bits := []flagBit{
		{11, "OF", "of"},
		{10, "DF", "df"},
		{9, "IF", "if"},
		{8, "TF", "tf"},
		{7, "SF", "sf"},
		{6, "ZF", "zf"},
		{4, "AF", "af"},
		{2, "PF", "pf"},
		{0, "CF", "cf"},
	}
	parts := make([]string, 0, len(bits))
	for _, fb := range bits {
		if f&(1<<fb.bit) != 0 {
			parts = append(parts, fb.on)
		} else {
			parts = append(parts, fb.off)
		}
	}
	return strings.Join(parts, " ")
}

// Diff returns the set of register names whose values changed compared to prev.
func (r Regs) Diff(prev Regs) map[string]bool {
	changed := make(map[string]bool)
	check := func(name string, a, b uint16) {
		if a != b {
			changed[name] = true
		}
	}
	check("AX", r.AX, prev.AX)
	check("BX", r.BX, prev.BX)
	check("CX", r.CX, prev.CX)
	check("DX", r.DX, prev.DX)
	check("SP", r.SP, prev.SP)
	check("BP", r.BP, prev.BP)
	check("SI", r.SI, prev.SI)
	check("DI", r.DI, prev.DI)
	check("CS", r.CS, prev.CS)
	check("IP", r.IP, prev.IP)
	check("DS", r.DS, prev.DS)
	check("ES", r.ES, prev.ES)
	check("SS", r.SS, prev.SS)
	check("FL", r.Flags, prev.Flags)
	return changed
}

// FormatSummary returns a compact multi-line register dump for CLI output.
func (r Regs) FormatSummary() string {
	return fmt.Sprintf(
		"AX=%04X  BX=%04X  CX=%04X  DX=%04X  SP=%04X  BP=%04X  SI=%04X  DI=%04X\n"+
			"CS=%04X  IP=%04X  DS=%04X  ES=%04X  SS=%04X  FL=%04X  [%s]",
		r.AX, r.BX, r.CX, r.DX, r.SP, r.BP, r.SI, r.DI,
		r.CS, r.IP, r.DS, r.ES, r.SS, r.Flags, FlagsString(r.Flags),
	)
}
