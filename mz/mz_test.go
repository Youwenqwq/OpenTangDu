package mz

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildMZ(pages, lastPage, crlc, cparhdr uint16, ss, sp, ip, cs uint16, body []byte) []byte {
	raw := make([]byte, int(cparhdr)*16+len(body))
	copy(raw, "MZ")
	binary.LittleEndian.PutUint16(raw[2:], lastPage)
	binary.LittleEndian.PutUint16(raw[4:], pages)
	binary.LittleEndian.PutUint16(raw[6:], crlc)
	binary.LittleEndian.PutUint16(raw[8:], cparhdr)
	binary.LittleEndian.PutUint16(raw[14:], ss)
	binary.LittleEndian.PutUint16(raw[16:], sp)
	binary.LittleEndian.PutUint16(raw[20:], ip)
	binary.LittleEndian.PutUint16(raw[22:], cs)
	binary.LittleEndian.PutUint16(raw[24:], 28)
	copy(raw[int(cparhdr)*16:], body)
	return raw
}

func TestParseMZRelocations(t *testing.T) {
	body := make([]byte, 64)
	binary.LittleEndian.PutUint16(body[2:], 0x1234)
	binary.LittleEndian.PutUint16(body[20:], 0xFF00) // wrap check
	raw := buildMZ(1, 128, 2, 4, 0x10, 0xFFFE, 0x0005, 0x20, body)
	// Reloc entries at offset 28: (off=2, seg=0), (off=4, seg=1)
	binary.LittleEndian.PutUint16(raw[28:], 2)
	binary.LittleEndian.PutUint16(raw[30:], 0)
	binary.LittleEndian.PutUint16(raw[32:], 4)
	binary.LittleEndian.PutUint16(raw[34:], 1)

	img, err := ParseMZ(raw, 0x0200)
	if err != nil {
		t.Fatalf("ParseMZ: %v", err)
	}
	if img.Format != "MZ" || img.RelocCount != 2 || img.BaseSeg != 0x0200 {
		t.Fatalf("unexpected metadata: %+v", img)
	}
	if img.EntryCS != 0x0220 || img.EntryIP != 5 || img.InitSS != 0x0210 || img.InitSP != 0xFFFE {
		t.Fatalf("unexpected entry/stack: %+v", img)
	}
	if len(img.Data) != 64 {
		t.Fatalf("image size = %d, want 64 (clamped to body)", len(img.Data))
	}
	if got := binary.LittleEndian.Uint16(img.Data[2:]); got != 0x1434 {
		t.Errorf("reloc[0] = 0x%04X, want 0x1434", got)
	}
	if got := binary.LittleEndian.Uint16(img.Data[20:]); got != 0x0100 {
		t.Errorf("reloc[1] wrap = 0x%04X, want 0x0100", got)
	}
}

func TestParseMZFullLastPageAndZMMagic(t *testing.T) {
	raw := buildMZ(1, 0, 0, 2, 0, 0x100, 0, 0, make([]byte, 512-32))
	copy(raw, "ZM")
	img, err := ParseMZ(raw, 0x1000)
	if err != nil {
		t.Fatalf("ParseMZ ZM: %v", err)
	}
	if len(img.Data) != 512-32 {
		t.Fatalf("full last page image size = %d, want %d", len(img.Data), 512-32)
	}
}

func TestParseMZClampsTruncatedImage(t *testing.T) {
	// Declares 512-byte image body but buffer ends early; must clamp safely.
	raw := buildMZ(2, 0, 0, 2, 0, 0, 0, 0, make([]byte, 10))
	img, err := ParseMZ(raw, 0x200)
	if err != nil {
		t.Fatalf("ParseMZ clamped: %v", err)
	}
	if len(img.Data) != 10 {
		t.Fatalf("clamped image size = %d, want 10", len(img.Data))
	}
}

func TestParseMZErrors(t *testing.T) {
	cases := map[string][]byte{
		"short":     make([]byte, 10),
		"bad magic": append([]byte("NO"), make([]byte, 64)...),
		"zero pages": func() []byte {
			return buildMZ(0, 0, 0, 2, 0, 0, 0, 0, nil)
		}(),
		"bad lastPage": buildMZ(1, 600, 0, 2, 0, 0, 0, 0, make([]byte, 64)),
		"hdr too big":  buildMZ(1, 0, 0, 0x100, 0, 0, 0, 0, nil),
		"reloc table oob": func() []byte {
			r := buildMZ(1, 64, 10, 2, 0, 0, 0, 0, make([]byte, 32))
			return r
		}(),
		"reloc target oob": func() []byte {
			r := buildMZ(1, 64, 1, 2, 0, 0, 0, 0, make([]byte, 32))
			binary.LittleEndian.PutUint16(r[28:], 0x10)
			binary.LittleEndian.PutUint16(r[30:], 0x10) // linear 0x110 > 32
			return r
		}(),
	}
	for name, raw := range cases {
		if _, err := ParseMZ(raw, 0x200); err == nil {
			t.Errorf("%s: expected error, got nil", name)
		}
	}
}

func TestLoadFileMZAndBIN(t *testing.T) {
	dir := t.TempDir()
	mzPath := filepath.Join(dir, "prog.exe")
	raw := buildMZ(1, 64, 0, 2, 1, 0x800, 0x10, 2, []byte{1, 2, 3})
	if err := os.WriteFile(mzPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	img, err := LoadFile(mzPath, 0x200)
	if err != nil {
		t.Fatalf("LoadFile MZ: %v", err)
	}
	if img.Path != mzPath || img.Format != "MZ" || img.EntryCS != 0x202 || img.InitSS != 0x201 || img.InitSP != 0x800 || img.EntryIP != 0x10 {
		t.Fatalf("MZ image fields: %+v", img)
	}
	if !bytes.Equal(img.Data, []byte{1, 2, 3}) {
		t.Fatalf("MZ data = %x", img.Data)
	}

	binPath := filepath.Join(dir, "prog.com")
	if err := os.WriteFile(binPath, []byte{0xB8, 0x34, 0x12, 0xCD, 0x20}, 0o644); err != nil {
		t.Fatal(err)
	}
	binImg, err := LoadFile(binPath, 0x0200)
	if err != nil {
		t.Fatalf("LoadFile BIN: %v", err)
	}
	if binImg.Format != "BIN" || binImg.EntryCS != 0x0200 || binImg.InitSS != 0x0200 || binImg.EntryIP != 0 || binImg.RelocCount != 0 {
		t.Fatalf("BIN image fields: %+v", binImg)
	}
	if !bytes.Equal(binImg.Data, []byte{0xB8, 0x34, 0x12, 0xCD, 0x20}) {
		t.Fatalf("BIN data = %x", binImg.Data)
	}

	if _, err := LoadFile(filepath.Join(dir, "missing.exe"), 0x200); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestEncodeTangduHex(t *testing.T) {
	data := make([]byte, 40)
	for i := range data {
		data[i] = byte(i)
	}
	got := EncodeTangduHex(0x0200, data)
	lines := strings.Split(strings.TrimSuffix(got, "\r\n"), "\r\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want 3: %q", len(lines), lines)
	}
	if !strings.HasPrefix(lines[0], ":2002000000") {
		t.Errorf("first line header = %q", lines[0][:12])
	}
	// Verify Intel-style checksum: sum of all hex bytes (except ':') == 0 mod 256.
	for i, line := range lines[:2] {
		var sum int
		hexPart := line[1:]
		for j := 0; j+1 < len(hexPart); j += 2 {
			var v byte
			if _, err := fmt.Sscanf(hexPart[j:j+2], "%02X", &v); err != nil {
				t.Fatalf("line %d bad hex: %v", i, err)
			}
			sum += int(v)
		}
		if sum%256 != 0 {
			t.Errorf("line %d checksum sum = %d, want multiple of 256", i, sum)
		}
	}
	if lines[2] != ":000200000001" {
		t.Errorf("end line = %q, want %q", lines[2], ":000200000001")
	}
	if !strings.HasPrefix(lines[1], ":08") {
		t.Errorf("second line = %q, want length 08", lines[1])
	}
}
