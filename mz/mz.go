// Package mz loads 16-bit DOS MZ executables and raw binary images and
// encodes load images into Tangdu segmented HEX records.
package mz

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Image describes a loadable 16-bit program image relocated to BaseSeg.
type Image struct {
	Path       string
	Format     string // "MZ" or "BIN"
	BaseSeg    uint16 // load paragraph segment (e.g. 0x0200)
	Data       []byte // relocated load image bytes to write at BaseSeg:0000
	EntryCS    uint16 // relocated CS (hdr.CS + BaseSeg)
	EntryIP    uint16 // initial IP
	InitSS     uint16 // relocated SS (hdr.SS + BaseSeg)
	InitSP     uint16 // initial SP
	RelocCount int
}

// LoadFile loads a 16-bit DOS MZ .exe (relocating all reloc entries by baseSeg)
// or a raw binary (.bin/.com) file if it does not start with "MZ"/"ZM".
func LoadFile(path string, baseSeg uint16) (*Image, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var img *Image
	if len(raw) >= 2 && (raw[0] == 'M' && raw[1] == 'Z' || raw[0] == 'Z' && raw[1] == 'M') {
		img, err = ParseMZ(raw, baseSeg)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
	} else {
		data := make([]byte, len(raw))
		copy(data, raw)
		img = &Image{
			Format:  "BIN",
			BaseSeg: baseSeg,
			Data:    data,
			EntryCS: baseSeg,
			EntryIP: 0,
			InitSS:  baseSeg,
		}
	}
	img.Path = path
	return img, nil
}

// ParseMZ parses a 16-bit DOS MZ executable buffer and applies segment relocations using baseSeg.
func ParseMZ(raw []byte, baseSeg uint16) (*Image, error) {
	if len(raw) < 28 {
		return nil, errors.New("MZ header too short: need at least 28 bytes")
	}
	if !((raw[0] == 'M' && raw[1] == 'Z') || (raw[0] == 'Z' && raw[1] == 'M')) {
		return nil, errors.New("invalid MZ magic")
	}
	lastPage := uint32(binary.LittleEndian.Uint16(raw[2:4]))
	pages := uint32(binary.LittleEndian.Uint16(raw[4:6]))
	crlc := int(binary.LittleEndian.Uint16(raw[6:8]))
	cparhdr := uint32(binary.LittleEndian.Uint16(raw[8:10]))
	ss := binary.LittleEndian.Uint16(raw[14:16])
	sp := binary.LittleEndian.Uint16(raw[16:18])
	ip := binary.LittleEndian.Uint16(raw[20:22])
	cs := binary.LittleEndian.Uint16(raw[22:24])
	lfarlc := uint32(binary.LittleEndian.Uint16(raw[24:26]))

	hdrBytes := cparhdr * 16
	if hdrBytes > uint32(len(raw)) {
		return nil, fmt.Errorf("MZ header size %d exceeds file size %d", hdrBytes, len(raw))
	}
	if pages == 0 {
		return nil, errors.New("MZ page count is zero")
	}
	fileSize := pages * 512
	if lastPage != 0 {
		if lastPage > 512 {
			return nil, fmt.Errorf("invalid MZ last-page byte count %d", lastPage)
		}
		fileSize -= 512 - lastPage
	}
	if fileSize < hdrBytes {
		return nil, fmt.Errorf("MZ file size %d smaller than header size %d", fileSize, hdrBytes)
	}
	avail := uint32(len(raw)) - hdrBytes
	imgSize := fileSize - hdrBytes
	if imgSize > avail {
		imgSize = avail
	}

	// Validate the full relocation table against the file before applying any.
	relocEnd := uint64(lfarlc) + uint64(crlc)*4
	if relocEnd > uint64(len(raw)) {
		return nil, fmt.Errorf("relocation table (offset %d, count %d) exceeds file size %d", lfarlc, crlc, len(raw))
	}

	imgData := make([]byte, imgSize)
	copy(imgData, raw[hdrBytes:hdrBytes+imgSize])

	for i := range crlc {
		pos := lfarlc + uint32(i)*4
		off := binary.LittleEndian.Uint16(raw[pos : pos+2])
		seg := binary.LittleEndian.Uint16(raw[pos+2 : pos+4])
		lin := uint32(seg)*16 + uint32(off)
		if lin+2 > uint32(len(imgData)) {
			return nil, fmt.Errorf("relocation %d target %d:0x%04X (linear %d) outside image of %d bytes", i, seg, off, lin, len(imgData))
		}
		val := binary.LittleEndian.Uint16(imgData[lin : lin+2])
		binary.LittleEndian.PutUint16(imgData[lin:lin+2], val+baseSeg)
	}

	return &Image{
		Format:     "MZ",
		BaseSeg:    baseSeg,
		Data:       imgData,
		EntryCS:    cs + baseSeg,
		EntryIP:    ip,
		InitSS:     ss + baseSeg,
		InitSP:     sp,
		RelocCount: crlc,
	}, nil
}

// EncodeTangduHex encodes img.Data at img.BaseSeg into Tangdu segmented HEX lines
// (":<LL><SSSS><OOOO>00<DATA><CS>\r\n" + ":00<SSSS>000001\r\n").
func EncodeTangduHex(seg uint16, data []byte) string {
	const chunk = 32
	var b strings.Builder
	for off := 0; off < len(data); off += chunk {
		end := off + chunk
		if end > len(data) {
			end = len(data)
		}
		part := data[off:end]
		ll := byte(len(part))
		sSeg := seg + uint16(off/16)
		sOff := uint16(off % 16)
		sum := int(ll) + int(byte(sSeg>>8)) + int(byte(sSeg)) + int(byte(sOff>>8)) + int(byte(sOff))
		fmt.Fprintf(&b, ":%02X%04X%04X00", ll, sSeg, sOff)
		for _, c := range part {
			b.WriteString(fmt.Sprintf("%02X", c))
			sum += int(c)
		}
		ck := byte(-sum)
		fmt.Fprintf(&b, "%02X\r\n", ck)
	}
	fmt.Fprintf(&b, ":00%04X000001\r\n", seg)
	return b.String()
}
