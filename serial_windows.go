//go:build windows

package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32        = syscall.NewLazyDLL("kernel32.dll")
	procGetCommStat = kernel32.NewProc("GetCommState")
	procSetCommStat = kernel32.NewProc("SetCommState")
	procSetTimeouts = kernel32.NewProc("SetCommTimeouts")
	procPurgeComm   = kernel32.NewProc("PurgeComm")
	procClearComm   = kernel32.NewProc("ClearCommError")
)

type winDCB struct {
	DCBlength  uint32
	BaudRate   uint32
	Flags      uint32
	wReserved  uint16
	XonLim     uint16
	XoffLim    uint16
	ByteSize   byte
	Parity     byte
	StopBits   byte
	XonChar    byte
	XoffChar   byte
	ErrorChar  byte
	EofChar    byte
	EvtChar    byte
	wReserved1 uint16
}

type winCommTimeouts struct {
	ReadIntervalTimeout         uint32
	ReadTotalTimeoutMultiplier  uint32
	ReadTotalTimeoutConstant    uint32
	WriteTotalTimeoutMultiplier uint32
	WriteTotalTimeoutConstant   uint32
}

type winCommStat struct {
	Flags    uint32
	cbInQue  uint32
	cbOutQue uint32
}

// SerialDevice implements Device over a Win32 COM port at 115200 8N1.
type SerialDevice struct {
	mu   sync.Mutex
	port string
	h    syscall.Handle
}

// OpenSerial opens a Windows COM port (e.g. "COM8") configured for TDX-PITE (115200 8N1).
func OpenSerial(port string) (*SerialDevice, error) {
	norm := strings.ToUpper(strings.TrimSpace(port))
	devPath := norm
	if !strings.HasPrefix(devPath, `\\.\`) {
		devPath = `\\.\` + devPath
	}
	p, err := syscall.UTF16PtrFromString(devPath)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w (close TDX-PITE.exe / Wmd86.exe if running)", norm, err)
	}

	var dcb winDCB
	dcb.DCBlength = uint32(unsafe.Sizeof(dcb))
	if r, _, e := procGetCommStat.Call(uintptr(h), uintptr(unsafe.Pointer(&dcb))); r == 0 {
		syscall.CloseHandle(h)
		return nil, fmt.Errorf("GetCommState: %w", e)
	}
	dcb.BaudRate = 115200
	dcb.ByteSize = 8
	dcb.Parity = 0   // NOPARITY
	dcb.StopBits = 0 // ONESTOPBIT
	dcb.Flags = 0x0001 | (1 << 4) | (1 << 12)
	if r, _, e := procSetCommStat.Call(uintptr(h), uintptr(unsafe.Pointer(&dcb))); r == 0 {
		syscall.CloseHandle(h)
		return nil, fmt.Errorf("SetCommState 115200 8N1: %w", e)
	}

	to := winCommTimeouts{
		ReadIntervalTimeout:         20,
		ReadTotalTimeoutMultiplier:  2,
		ReadTotalTimeoutConstant:    150,
		WriteTotalTimeoutMultiplier: 5,
		WriteTotalTimeoutConstant:   500,
	}
	procSetTimeouts.Call(uintptr(h), uintptr(unsafe.Pointer(&to)))
	procPurgeComm.Call(uintptr(h), 0x000F)

	return &SerialDevice{port: norm, h: h}, nil
}

func (d *SerialDevice) PortName() string { return d.port }

func (d *SerialDevice) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.h != 0 && d.h != syscall.InvalidHandle {
		err := syscall.CloseHandle(d.h)
		d.h = syscall.InvalidHandle
		return err
	}
	return nil
}

func (d *SerialDevice) purgeLocked() {
	procPurgeComm.Call(uintptr(d.h), 0x000F)
}

func (d *SerialDevice) writeBytesLocked(data []byte, byteDelay time.Duration) error {
	for _, b := range data {
		var n uint32
		if err := syscall.WriteFile(d.h, []byte{b}, &n, nil); err != nil {
			return err
		}
		if byteDelay > 0 {
			if byteDelay < time.Millisecond {
				// Windows time.Sleep rounds up to ~15.6ms; spin for sub-ms UART pacing.
				until := time.Now().Add(byteDelay)
				for time.Now().Before(until) {
				}
			} else {
				time.Sleep(byteDelay)
			}
		}
	}
	return nil
}

func (d *SerialDevice) readAvailableLocked() ([]byte, error) {
	var errs uint32
	var stat winCommStat
	procClearComm.Call(uintptr(d.h), uintptr(unsafe.Pointer(&errs)), uintptr(unsafe.Pointer(&stat)))
	if stat.cbInQue == 0 {
		return nil, nil
	}
	buf := make([]byte, stat.cbInQue)
	var n uint32
	if err := syscall.ReadFile(d.h, buf, &n, nil); err != nil {
		return nil, err
	}
	return buf[:n], nil
}

func (d *SerialDevice) readUntilLocked(wantBytes int, timeout time.Duration) ([]byte, error) {
	deadline := time.Now().Add(timeout)
	var out []byte
	for time.Now().Before(deadline) {
		chunk, err := d.readAvailableLocked()
		if err != nil {
			return out, err
		}
		if len(chunk) > 0 {
			out = append(out, chunk...)
			if wantBytes > 0 && len(out) >= wantBytes {
				return out, nil
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	return out, nil
}

// unlockIOBusLocked performs the TDX-PITE CPLD I/O-bus unlock handshake on ports
// 0740H..074AH (matching TDX-PITE.exe at 0x459380..0x4597b0). Without this post-RESET
// sequence, external IOY0..IOY3 chip selects (8255, ADC0809, 8254) remain gated off.
func (d *SerialDevice) unlockIOBusLocked() {
	cmds := []string{
		"\rO0740 2F\r\n",
		"\rO0742 A0\r\n",
		"\rO0744 B9\r\n",
		"\rI0748\r\n",
		"\rI074A\r\n",
		"\r",
	}
	d.purgeLocked()
	for _, c := range cmds {
		_ = d.writeBytesLocked([]byte(c), 2*time.Millisecond)
		_, _ = d.readUntilLocked(16, 40*time.Millisecond)
	}
	d.purgeLocked()
}

// Handshake performs the Tangdu FPGA *P# unlock (if needed), enables the CPLD IOY bus,
// and verifies the monitor prompt.
func (d *SerialDevice) Handshake() (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	// 1. Check if monitor is already unlocked with \r8\r
	d.purgeLocked()
	if err := d.writeBytesLocked([]byte{0x0D, '8', 0x0D}, 2*time.Millisecond); err != nil {
		return "", err
	}
	resp, _ := d.readUntilLocked(7, 180*time.Millisecond)
	if bytes.Contains(resp, []byte(">")) {
		d.unlockIOBusLocked()
		return "TDX-PITE monitor ready (already unlocked)", nil
	}

	// 1b. If a user program is currently running, send Ctrl-C (3x) to return to monitor.
	_ = d.writeBytesLocked([]byte{0x03, 0x03, 0x03}, 20*time.Millisecond)
	_, _ = d.readUntilLocked(3, 180*time.Millisecond)
	d.purgeLocked()
	if err := d.writeBytesLocked([]byte{0x0D, '8', 0x0D}, 2*time.Millisecond); err != nil {
		return "", err
	}
	resp, _ = d.readUntilLocked(7, 180*time.Millisecond)
	if bytes.Contains(resp, []byte(">")) {
		d.unlockIOBusLocked()
		return "TDX-PITE monitor ready (interrupted running program)", nil
	}

	// 2. Send FPGA unlock sequence: *P# + 3 bytes
	d.purgeLocked()
	if err := d.writeBytesLocked([]byte{'*', 'P', '#', 0x12, 0x34, 0x56}, 10*time.Millisecond); err != nil {
		return "", err
	}
	fpgaResp, _ := d.readUntilLocked(1, 350*time.Millisecond)

	// 3. Send 0x01 wakeup and \r8\r link check
	if err := d.writeBytesLocked([]byte{0x01}, 5*time.Millisecond); err != nil {
		return "", err
	}
	_, _ = d.readUntilLocked(3, 200*time.Millisecond)

	d.purgeLocked()
	if err := d.writeBytesLocked([]byte{0x0D, '8', 0x0D}, 2*time.Millisecond); err != nil {
		return "", err
	}
	resp, _ = d.readUntilLocked(7, 300*time.Millisecond)
	if !bytes.Contains(resp, []byte(">")) {
		return "", fmt.Errorf("no monitor response on %s (fpga=% X, resp=% X); check power or press hardware RESET", d.port, fpgaResp, resp)
	}
	// Match TDX-PITE.exe (0x444dfc / 0x445417): write 0x11 to monitor flag 0000:04FF,
	// then run the CPLD 0740H..074AH handshake to enable IOY0..IOY3 peripherals.
	d.purgeLocked()
	initFlag := []byte{0x0D, '2', 0x0D, 0x00, 0x00, 0x04, 0xFF, 0x01, 0x11, 0x0D}
	_ = d.writeBytesLocked(initFlag, 2*time.Millisecond)
	_, _ = d.readUntilLocked(7, 150*time.Millisecond)
	d.unlockIOBusLocked()
	return fmt.Sprintf("TDX-PITE monitor online (fpga=% X)", fpgaResp), nil
}

func (d *SerialDevice) readAfterMarkerLocked(marker []byte, payloadLen int, timeout time.Duration) ([]byte, error) {
	deadline := time.Now().Add(timeout)
	var out []byte
	for time.Now().Before(deadline) {
		chunk, err := d.readAvailableLocked()
		if err != nil {
			return nil, err
		}
		if len(chunk) > 0 {
			out = append(out, chunk...)
			if idx := bytes.Index(out, marker); idx >= 0 {
				after := out[idx+len(marker):]
				if len(after) >= payloadLen {
					return after[:payloadLen], nil
				}
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	if idx := bytes.Index(out, marker); idx >= 0 {
		return out[idx+len(marker):], nil
	}
	return out, nil
}

// ReadRegs queries all 14 8086 CPU registers via \r3\r.
func (d *SerialDevice) ReadRegs() (Regs, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.purgeLocked()
	if err := d.writeBytesLocked([]byte{0x0D, '3', 0x0D}, 2*time.Millisecond); err != nil {
		return Regs{}, err
	}
	raw, err := d.readAfterMarkerLocked([]byte("3\r\n>"), 28, 500*time.Millisecond)
	if err != nil {
		return Regs{}, err
	}
	return ParseRegs28(raw)
}

// SetEntry writes CS:IP into the monitor's entry slot at 0000:047C.
func (d *SerialDevice) SetEntry(cs, ip uint16) error {
	payload := []byte{
		byte(ip & 0xFF), byte(ip >> 8),
		byte(cs & 0xFF), byte(cs >> 8),
	}
	return d.WriteMem(0x0000, 0x047C, payload)
}

// ReadMem reads length bytes from seg:off via \r1\r (automatically chunked in 128-byte blocks).
func (d *SerialDevice) ReadMem(seg, off uint16, length int) ([]byte, error) {
	if length <= 0 {
		return nil, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	const maxChunk = 128
	result := make([]byte, 0, length)
	baseLin := LinearAddr(seg, off)

	for pos := 0; pos < length; pos += maxChunk {
		n := length - pos
		if n > maxChunk {
			n = maxChunk
		}
		curLin := baseLin + uint32(pos)
		cSeg, cOff := uint16(curLin>>4), uint16(curLin&0xF)

		d.purgeLocked()
		cmd := []byte{
			0x0D, '1', 0x0D,
			byte(cSeg >> 8), byte(cSeg & 0xFF),
			byte(cOff >> 8), byte(cOff & 0xFF),
			byte(n >> 8), byte(n & 0xFF),
		}
		if err := d.writeBytesLocked(cmd, 2*time.Millisecond); err != nil {
			return nil, err
		}
		raw, err := d.readAfterMarkerLocked([]byte("1\r\n>"), n, 600*time.Millisecond)
		if err != nil {
			return nil, err
		}
		if len(raw) < n {
			return nil, fmt.Errorf("short ReadMem at %04X:%04X: got %d bytes, want %d", cSeg, cOff, len(raw), n)
		}
		result = append(result, raw[:n]...)
	}
	return result, nil
}

// WriteMem writes data to seg:off via \r2\r (chunked in 64-byte blocks).
func (d *SerialDevice) WriteMem(seg, off uint16, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	const maxChunk = 64
	baseLin := LinearAddr(seg, off)
	for pos := 0; pos < len(data); pos += maxChunk {
		end := pos + maxChunk
		if end > len(data) {
			end = len(data)
		}
		chunk := data[pos:end]
		curLin := baseLin + uint32(pos)
		cSeg, cOff := uint16(curLin>>4), uint16(curLin&0xF)

		d.purgeLocked()
		cmd := make([]byte, 0, 8+len(chunk))
		cmd = append(cmd,
			0x0D, '2', 0x0D,
			byte(cSeg>>8), byte(cSeg&0xFF),
			byte(cOff>>8), byte(cOff&0xFF),
			byte(len(chunk)),
		)
		cmd = append(cmd, chunk...)
		if err := d.writeBytesLocked(cmd[:8], 1*time.Millisecond); err != nil {
			return err
		}
		if err := d.writeBytesLocked(cmd[8:], 500*time.Microsecond); err != nil {
			return err
		}
		resp, err := d.readUntilLocked(7, 300*time.Millisecond)
		if err != nil {
			return err
		}
		if !bytes.Contains(resp, []byte(">")) {
			return fmt.Errorf("WriteMem at %04X:%04X: no monitor ack (resp=% X)", cSeg, cOff, resp)
		}
	}
	return nil
}

// Step executes a single 8086 instruction via \rT\r and returns the resulting CS:IP.
func (d *SerialDevice) Step() (uint16, uint16, error) {
	d.mu.Lock()
	d.purgeLocked()
	if err := d.writeBytesLocked([]byte{0x0D, 'T', 0x0D}, 2*time.Millisecond); err != nil {
		d.mu.Unlock()
		return 0, 0, err
	}
	raw, err := d.readAfterMarkerLocked([]byte{0xC1}, 4, 500*time.Millisecond)
	// Drain trailing "\r\n>" prompt so the next command sees a clean buffer.
	_, _ = d.readUntilLocked(3, 40*time.Millisecond)
	d.mu.Unlock()
	if err != nil {
		return 0, 0, err
	}
	if len(raw) >= 4 {
		cs := binary.BigEndian.Uint16(raw[0:2])
		ip := binary.BigEndian.Uint16(raw[2:4])
		return cs, ip, nil
	}
	// Fallback: read registers directly
	r, err := d.ReadRegs()
	if err != nil {
		return 0, 0, fmt.Errorf("step completed but failed to read regs: %w", err)
	}
	return r.CS, r.IP, nil
}

// Run starts continuous execution via \rG\r.
func (d *SerialDevice) Run() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.purgeLocked()
	if err := d.writeBytesLocked([]byte{0x0D, 'G', 0x0D}, 2*time.Millisecond); err != nil {
		return err
	}
	// Drain initial "\r\n>G\r\n>" echo
	_, _ = d.readUntilLocked(7, 80*time.Millisecond)
	return nil
}

// RunTo executes until reaching breakpoint cs:ip via \rB\r SSSS:OOOO\r\r.
func (d *SerialDevice) RunTo(cs, ip uint16) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.purgeLocked()
	cmd := fmt.Sprintf("\rB\r%04X:%04X\r\r", cs, ip)
	if err := d.writeBytesLocked([]byte(cmd), 2*time.Millisecond); err != nil {
		return err
	}
	_, _ = d.readUntilLocked(7, 150*time.Millisecond)
	return nil
}

// Stop sends Ctrl-C (0x03 0x03) to interrupt a running 8086 program.
func (d *SerialDevice) Stop() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.writeBytesLocked([]byte{0x03, 0x03}, 5*time.Millisecond); err != nil {
		return err
	}
	_, _ = d.readUntilLocked(3, 250*time.Millisecond)
	return nil
}

// Reset sends \r0\r to soft-reset the monitor and re-unlocks the FPGA.
func (d *SerialDevice) Reset() error {
	d.mu.Lock()
	d.purgeLocked()
	if err := d.writeBytesLocked([]byte{0x0D, '0', 0x0D}, 2*time.Millisecond); err != nil {
		d.mu.Unlock()
		return err
	}
	_, _ = d.readUntilLocked(10, 350*time.Millisecond)
	d.mu.Unlock()
	time.Sleep(250 * time.Millisecond)
	_, err := d.Handshake()
	return err
}

// ReadConsole reads any pending host console output (e.g., INT 21h/02h) up to timeout.
func (d *SerialDevice) ReadConsole(timeout time.Duration) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.readUntilLocked(0, timeout)
}

// WriteConsole sends raw bytes (e.g., keyboard input for INT 21h/01h) to the running program.
func (d *SerialDevice) WriteConsole(data []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.writeBytesLocked(data, 2*time.Millisecond)
}
