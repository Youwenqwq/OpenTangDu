package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// DefaultLoadSeg is the default paragraph base segment (0800:0000 = linear 0x08000),
// placed strictly above the IVT (0000:0000..03FF), monitor RAM (0000:0400..04FF),
// and the monitor's default stack (0000:7FFC), avoiding stack corruption on large >24KB .exe images.
const DefaultLoadSeg uint16 = 0x0800

// Device abstracts the TDX-PITE 8086 serial monitor protocol.
type Device interface {
	PortName() string
	Handshake() (string, error)
	ReadRegs() (Regs, error)
	SetEntry(cs, ip uint16) error
	SetStack(ss, sp uint16) error
	ReadMem(seg, off uint16, length int) ([]byte, error)
	WriteMem(seg, off uint16, data []byte) error
	Step() (cs, ip uint16, err error)
	Run() error
	RunTo(cs, ip uint16) error
	Stop() error
	Reset() error
	ReadConsole(timeout time.Duration) ([]byte, error)
	WriteConsole(data []byte) error
	Close() error
}

// ParseSegOff parses "SSSS:OOOO" (hex) or a single hex offset (using defaultSeg).
func ParseSegOff(s string, defaultSeg uint16) (uint16, uint16, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	s = strings.TrimPrefix(s, "0X")
	if strings.Contains(s, ":") {
		parts := strings.SplitN(s, ":", 2)
		segStr := strings.TrimPrefix(strings.TrimSpace(parts[0]), "0X")
		offStr := strings.TrimPrefix(strings.TrimSpace(parts[1]), "0X")
		seg, err := strconv.ParseUint(segStr, 16, 16)
		if err != nil {
			return 0, 0, fmt.Errorf("invalid segment %q: %w", parts[0], err)
		}
		off, err := strconv.ParseUint(offStr, 16, 16)
		if err != nil {
			return 0, 0, fmt.Errorf("invalid offset %q: %w", parts[1], err)
		}
		return uint16(seg), uint16(off), nil
	}
	off, err := strconv.ParseUint(s, 16, 16)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid address %q: %w", s, err)
	}
	return defaultSeg, uint16(off), nil
}

// LinearAddr converts 8086 seg:off to a 20-bit linear address.
func LinearAddr(seg, off uint16) uint32 {
	return (uint32(seg) << 4) + uint32(off)
}

// LinearToSegOff normalizes a linear address into seg:off (with off in 0..15 or segment-aligned).
func LinearToSegOff(lin uint32) (uint16, uint16) {
	return uint16((lin >> 4) & 0xFFFF), uint16(lin & 0xF)
}

// UploadBytes writes arbitrary-length data starting at seg:off using chunked WriteMem,
// with optional read-back verification and progress callback.
func UploadBytes(dev Device, seg, off uint16, data []byte, verify bool, onProgress func(done, total int)) error {
	const chunkSize = 64
	total := len(data)
	baseLin := LinearAddr(seg, off)
	for pos := 0; pos < total; pos += chunkSize {
		end := pos + chunkSize
		if end > total {
			end = total
		}
		curLin := baseLin + uint32(pos)
		cSeg, cOff := uint16(curLin>>4), uint16(curLin&0xF)
		if err := dev.WriteMem(cSeg, cOff, data[pos:end]); err != nil {
			return fmt.Errorf("write chunk at %04X:%04X (offset %d/%d): %w", cSeg, cOff, pos, total, err)
		}
		if onProgress != nil {
			onProgress(end, total)
		}
	}
	if verify {
		const readChunk = 128
		for pos := 0; pos < total; pos += readChunk {
			end := pos + readChunk
			if end > total {
				end = total
			}
			curLin := baseLin + uint32(pos)
			cSeg, cOff := uint16(curLin>>4), uint16(curLin&0xF)
			got, err := dev.ReadMem(cSeg, cOff, end-pos)
			if err != nil {
				return fmt.Errorf("verify read at %04X:%04X: %w", cSeg, cOff, err)
			}
			for i := range got {
				if got[i] != data[pos+i] {
					return fmt.Errorf("verify mismatch at %04X:%04X (+%d): got %02X, want %02X",
						cSeg, cOff, i, got[i], data[pos+i])
				}
			}
		}
	}
	return nil
}
