package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// mockDevice is an in-memory Device implementation for unit-testing the TUI and helpers.
type mockDevice struct {
	mu sync.Mutex

	port string
	regs Regs
	mem  []byte // 1 MiB flat physical address space indexed by LinearAddr(seg, off)

	consoleOut []byte
	consoleIn  []byte

	entryCS, entryIP uint16
	stepCount        int
	runCount         int
	runToSeg         uint16
	runToOff         uint16
	runToCount       int
	stopCount        int
	resetCount       int
	handshakeCount   int
	closed           bool

	err error // injected failure for ReadRegs / Step / Run etc.
}

func newMockDevice(port string) *mockDevice {
	return &mockDevice{
		port: port,
		mem:  make([]byte, 1<<20),
		regs: Regs{
			CS: 0x0200, IP: 0x0000, DS: 0x0200, SS: 0x0300, SP: 0xFFFE,
			ES: 0x0000, BP: 0xFF00, AX: 0x1111, BX: 0x2222, CX: 0x3333,
			DX: 0x4444, SI: 0x5555, DI: 0x6666, Flags: 0x0246,
		},
	}
}

func (d *mockDevice) PortName() string { return d.port }

func (d *mockDevice) Handshake() (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.handshakeCount++
	if d.err != nil {
		return "", d.err
	}
	return "mock monitor ready", nil
}

func (d *mockDevice) ReadRegs() (Regs, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return Regs{}, d.err
	}
	return d.regs, nil
}

func (d *mockDevice) SetEntry(cs, ip uint16) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.entryCS, d.entryIP = cs, ip
	binary.LittleEndian.PutUint16(d.mem[0x047C:], ip)
	binary.LittleEndian.PutUint16(d.mem[0x047E:], cs)
	return nil
}

func (d *mockDevice) ReadMem(seg, off uint16, length int) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return nil, d.err
	}
	if length <= 0 {
		return nil, nil
	}
	lin := LinearAddr(seg, off)
	out := make([]byte, length)
	for i := range length {
		out[i] = d.mem[(lin+uint32(i))&0xFFFFF]
	}
	return out, nil
}

func (d *mockDevice) WriteMem(seg, off uint16, data []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return d.err
	}
	lin := LinearAddr(seg, off)
	for i, b := range data {
		d.mem[(lin+uint32(i))&0xFFFFF] = b
	}
	return nil
}

func (d *mockDevice) Step() (uint16, uint16, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return 0, 0, d.err
	}
	d.stepCount++
	d.regs.IP += 3
	d.regs.AX += 1
	return d.regs.CS, d.regs.IP, nil
}

func (d *mockDevice) Run() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return d.err
	}
	d.runCount++
	return nil
}

func (d *mockDevice) RunTo(cs, ip uint16) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return d.err
	}
	d.runToCount++
	d.runToSeg, d.runToOff = cs, ip
	return nil
}

func (d *mockDevice) Stop() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return d.err
	}
	d.stopCount++
	return nil
}

func (d *mockDevice) Reset() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return d.err
	}
	d.resetCount++
	d.regs.IP = 0
	d.regs.AX = 0
	return nil
}

func (d *mockDevice) ReadConsole(timeout time.Duration) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.consoleOut) == 0 {
		return nil, nil
	}
	n := min(len(d.consoleOut), 64)
	out := append([]byte(nil), d.consoleOut[:n]...)
	d.consoleOut = d.consoleOut[n:]
	return out, nil
}

func (d *mockDevice) WriteConsole(data []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.consoleIn = append(d.consoleIn, data...)
	return nil
}

func (d *mockDevice) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	return nil
}

func keyRunes(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func keySpecial(t tea.KeyType) tea.KeyMsg {
	return tea.KeyMsg{Type: t}
}

func TestParseSegOff(t *testing.T) {
	cases := []struct {
		in      string
		defSeg  uint16
		wantSeg uint16
		wantOff uint16
		wantErr bool
	}{
		{"0200:1234", 0x0200, 0x0200, 0x1234, false},
		{"  0x03a0:0X00ff ", 0x0200, 0x03A0, 0x00FF, false},
		{"abcd:EF01", 0x0100, 0xABCD, 0xEF01, false},
		{"1A2B", 0x0500, 0x0500, 0x1A2B, false},
		{"0x0010", 0x0200, 0x0200, 0x0010, false},
		{"GGGG:0000", 0x0200, 0, 0, true},
		{"0200:ZZZZ", 0x0200, 0, 0, true},
		{"10000", 0x0200, 0, 0, true},
		{"", 0x0200, 0, 0, true},
	}
	for _, tc := range cases {
		seg, off, err := ParseSegOff(tc.in, tc.defSeg)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseSegOff(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && (seg != tc.wantSeg || off != tc.wantOff) {
			t.Errorf("ParseSegOff(%q) = %04X:%04X, want %04X:%04X", tc.in, seg, off, tc.wantSeg, tc.wantOff)
		}
	}

	if lin := LinearAddr(0x0200, 0x0010); lin != 0x02010 {
		t.Fatalf("LinearAddr(0200, 0010) = %X, want 02010", lin)
	}
	seg, off := LinearToSegOff(0x02013)
	if seg != 0x0201 || off != 3 {
		t.Fatalf("LinearToSegOff(02013) = %04X:%04X", seg, off)
	}
}

func TestRegsParseFlagsDiffAndSummary(t *testing.T) {
	// Monitor word order: CS, IP, DS, AX, FL, ES, SS, BP, SP, SI, DI, BX, CX, DX.
	words := []uint16{0xF800, 0x047C, 0x0200, 0x1234, 0x0FD5, 0x0300, 0x0400, 0x0500, 0xFFFE, 0x0600, 0x0700, 0x0800, 0x0900, 0x0A00}
	raw := make([]byte, 28)
	for i, w := range words {
		binary.BigEndian.PutUint16(raw[i*2:], w)
	}
	// ParseRegs28 uses the last 28 bytes, tolerating leading echo bytes.
	padded := append([]byte("3\r\n>"), raw...)
	r, err := ParseRegs28(padded)
	if err != nil {
		t.Fatalf("ParseRegs28: %v", err)
	}
	if r.CS != 0xF800 || r.IP != 0x047C || r.AX != 0x1234 || r.Flags != 0x0FD5 || r.DX != 0x0A00 || r.SP != 0xFFFE {
		t.Fatalf("unexpected decoded regs: %+v", r)
	}
	if _, err := ParseRegs28(make([]byte, 27)); err == nil {
		t.Fatal("expected error on 27-byte payload")
	}

	next := r
	next.AX = 0x5678
	next.Flags ^= (1 << 0) | (1 << 6)
	diff := next.Diff(r)
	if len(diff) != 2 || !diff["AX"] || !diff["FL"] || diff["BX"] {
		t.Fatalf("unexpected Diff result: %v", diff)
	}

	if got := FlagsString(0); got != "of df if tf sf zf af pf cf" {
		t.Fatalf("FlagsString(0) = %q", got)
	}
	if got := FlagsString(0x0FD5); got != "OF DF IF TF SF ZF AF PF CF" {
		t.Fatalf("FlagsString(0x0FD5) = %q", got)
	}
	sum := r.FormatSummary()
	for _, want := range []string{"AX=1234", "CS=F800", "IP=047C", "FL=0FD5", "OF DF"} {
		if !strings.Contains(sum, want) {
			t.Errorf("FormatSummary missing %q in:\n%s", want, sum)
		}
	}
}

func TestUploadBytesWithMockDevice(t *testing.T) {
	dev := newMockDevice("COM9")
	payload := make([]byte, 200)
	for i := range payload {
		payload[i] = byte(i)
	}
	called := 0
	err := UploadBytes(dev, 0x0200, 0, payload, true, func(done, total int) {
		called++
		if done > total {
			t.Errorf("done %d > total %d", done, total)
		}
	})
	if err != nil {
		t.Fatalf("UploadBytes: %v", err)
	}
	if called == 0 {
		t.Fatal("progress callback never invoked")
	}
	got, _ := dev.ReadMem(0x0200, 0, len(payload))
	if !bytes.Equal(got, payload) {
		t.Fatal("uploaded payload mismatch in mock memory")
	}
}

func TestListPathCandidatesExeBinFirst(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"alpha.bin", "zeta.EXE", "readme.txt", "notes.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "binaries"), 0700); err != nil {
		t.Fatal(err)
	}

	sep := string(filepath.Separator)
	cands := listPathCandidates(dir+sep, 10)
	if len(cands) != 3 {
		t.Fatalf("got %d candidates (%+v), want 3 (2 exe/bin + 1 dir)", len(cands), cands)
	}
	// alpha.bin and zeta.EXE come before the directory; hidden/other extensions excluded with empty prefix.
	if cands[0].IsDir || cands[1].IsDir || !cands[2].IsDir {
		t.Fatalf("expected .bin/.exe before dir, got %+v", cands)
	}
	if filepath.Base(cands[0].Display) != "alpha.bin" || filepath.Base(cands[1].Display) != "zeta.EXE" {
		t.Fatalf("unexpected exe/bin order: %+v", cands)
	}

	filtered := listPathCandidates(filepath.Join(dir, "README"), 10)
	if len(filtered) != 1 || filepath.Base(filtered[0].Display) != "readme.txt" {
		t.Fatalf("case-insensitive prefix match failed: %+v", filtered)
	}

	cleaned := cleanDroppedPath(`& "C:\demo\my prog.exe"  `)
	if cleaned != `C:\demo\my prog.exe` {
		t.Fatalf("cleanDroppedPath = %q", cleaned)
	}
}

func TestParsePokeSpec(t *testing.T) {
	seg, off, data, err := parsePokeSpec("0200:0010 B8 34 12", 0x0100, 0x0020)
	if err != nil || seg != 0x0200 || off != 0x0010 || !bytes.Equal(data, []byte{0xB8, 0x34, 0x12}) {
		t.Fatalf("parsePokeSpec full: %04X:%04X % X %v", seg, off, data, err)
	}
	seg, off, data, err = parsePokeSpec("0xAB", 0x0100, 0x0020)
	if err != nil || seg != 0x0100 || off != 0x0020 || !bytes.Equal(data, []byte{0xAB}) {
		t.Fatalf("parsePokeSpec default addr: %04X:%04X % X %v", seg, off, data, err)
	}
	if _, _, _, err := parsePokeSpec("0200:0010 ZZ", 0, 0); err == nil {
		t.Fatal("expected error for non-hex byte")
	}
}

func TestTUIHeaderBadgesTabsAndGeometry(t *testing.T) {
	dev := newMockDevice("COM8")
	m := newTUIModel(dev)

	for _, sz := range [][2]int{{100, 28}, {120, 32}, {140, 40}} {
		m.width, m.height = sz[0], sz[1]
		v := m.View()
		if h := lipgloss.Height(v); h != m.height {
			t.Fatalf("View height = %d, want %d (width=%d)", h, m.height, m.width)
		}
		for i, line := range strings.Split(v, "\n") {
			if w := lipgloss.Width(line); w != m.width {
				t.Fatalf("line %d width %d, want exact %d:\n%s", i, w, m.width, line)
			}
		}
	}

	v := m.View()
	for _, want := range []string{"OpenTDX-PITE", "COM8", "HALTED", "1 代码", "2 内存", "3 控制台", "FLAGS", "STACK"} {
		if !strings.Contains(v, want) {
			t.Errorf("HALTED view missing %q", want)
		}
	}

	// Tab keys.
	nm, _ := m.Update(keyRunes("2"))
	m = nm.(tuiModel)
	if m.tab != tabMem || !strings.Contains(m.View(), fmt.Sprintf("MEM %04X:0000", DefaultLoadSeg)) {
		t.Fatalf("key 2 did not switch to memory tab")
	}
	nm, _ = m.Update(keyRunes("3"))
	m = nm.(tuiModel)
	if m.tab != tabConsole {
		t.Fatalf("key 3 did not switch to console tab")
	}

	// Mouse click on right tabs.
	for _, sp := range m.tabSpans() {
		nm, _ = m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, Y: bodyTopRow + 1, X: (sp.x1 + sp.x2) / 2})
		m = nm.(tuiModel)
		if m.tab != sp.tab {
			t.Fatalf("clicking tab span %+v selected tab %v", sp, m.tab)
		}
	}

	// Disconnected badge.
	nm, _ = m.Update(tuiStateMsg{label: "Refresh", err: errors.New("serial timeout")})
	m = nm.(tuiModel)
	if m.connected || !strings.Contains(m.View(), "DISCONNECTED") {
		t.Fatal("expected DISCONNECTED badge after refresh error")
	}
}

func TestTUIStepRunConsoleStopCycle(t *testing.T) {
	dev := newMockDevice("COM5")
	m := newTUIModel(dev)
	m.width, m.height = 120, 32

	// Initial refresh via Init.
	initMsg := m.Init()()
	nm, _ := m.Update(initMsg)
	m = nm.(tuiModel)
	if !m.hasRegs || m.regs.AX != 0x1111 {
		t.Fatalf("Init did not populate regs: %+v", m.regs)
	}

	// Single step: updates regs and highlights diff.
	nm, cmd := m.Update(keyRunes("s"))
	m = nm.(tuiModel)
	if !m.busy || cmd == nil {
		t.Fatal("S did not start busy step command")
	}
	nm, _ = m.Update(cmd())
	m = nm.(tuiModel)
	if m.busy || dev.stepCount != 1 || m.regs.IP != 0x0003 || m.regs.AX != 0x1112 || !m.diff["AX"] || !m.diff["IP"] {
		t.Fatalf("step state mismatch: busy=%v regs=%+v diff=%v", m.busy, m.regs, m.diff)
	}
	// Code view marks current CS:IP with '>'.
	if !strings.Contains(m.View(), ">") {
		t.Fatal("code view missing '>' marker")
	}

	// Run -> RUNNING badge and stopwatch.
	nm, cmd = m.Update(keyRunes("r"))
	m = nm.(tuiModel)
	runStartMsg := cmd()
	nm, pollCmd := m.Update(runStartMsg)
	m = nm.(tuiModel)
	if !m.running || pollCmd == nil || !strings.Contains(m.View(), "RUNNING") {
		t.Fatal("R did not enter RUNNING state with console poll scheduled")
	}
	if !strings.Contains(m.View(), formatElapsed(time.Since(m.runStart))) {
		t.Fatal("running header missing stopwatch")
	}

	// Step while running is ignored.
	nm, cmd = m.Update(keyRunes("s"))
	m = nm.(tuiModel)
	if cmd != nil || m.busy {
		t.Fatal("S should be ignored while running")
	}

	// Console output arrives during run.
	_ = pollCmd
	nm, nextPoll := m.Update(tuiConsoleMsg{data: []byte("HELLO8086")})
	m = nm.(tuiModel)
	if nextPoll == nil || !strings.Contains(string(m.console), "HELLO8086") {
		t.Fatal("console message not appended or poll chain broken")
	}
	nm, _ = m.Update(keyRunes("3"))
	m = nm.(tuiModel)
	if !strings.Contains(m.View(), "HELLO8086") {
		t.Fatal("console tab view missing serial output")
	}

	// Stop via X.
	nm, stopCmd := m.Update(keyRunes("x"))
	m = nm.(tuiModel)
	if !m.busy || stopCmd == nil {
		t.Fatal("X did not start stop command")
	}
	nm, _ = m.Update(stopCmd())
	m = nm.(tuiModel)
	if m.running || m.busy || dev.stopCount != 1 || !strings.Contains(m.View(), "HALTED") {
		t.Fatalf("stop transition failed: running=%v stopCount=%d", m.running, dev.stopCount)
	}

	// Late console message after stop must not reschedule polling.
	_, latePoll := m.Update(tuiConsoleMsg{data: []byte("LATE")})
	if latePoll != nil {
		t.Fatal("late console message rescheduled polling after stop")
	}
}

func TestTUIStackAndBreakpointAndMemoryActions(t *testing.T) {
	dev := newMockDevice("COM6")
	// Put 8 stack words at SS:SP and NOPs with a JMP at code start.
	words := []uint16{0x1111, 0x2222, 0x3333, 0x4444, 0x5555, 0x6666, 0x7777, 0x8888}
	for i, w := range words {
		binary.LittleEndian.PutUint16(dev.mem[LinearAddr(0x0300, 0xFFFE)+uint32(i*2):], w)
	}
	// CS=0200, IP=0000: mov ax,1234h (3B) + nop + nop + nop ...
	copy(dev.mem[LinearAddr(0x0200, 0):], []byte{0xB8, 0x34, 0x12, 0x90, 0x90, 0x90, 0x90, 0x90})

	m := newTUIModel(dev)
	m.width, m.height = 120, 32
	nm, _ := m.Update(m.Init()())
	m = nm.(tuiModel)

	v := m.View()
	// Top of stack word (first pushed = highest address? Stack grows down: word at [SS:SP] is top).
	if !strings.Contains(v, "1111") || !strings.Contains(v, "2222") {
		t.Fatalf("stack view missing top words:\n%s", v)
	}
	if !strings.Contains(v, ">  0200:0000") && !strings.Contains(v, ">") {
		t.Fatal("code view missing current IP marker")
	}
	// '>' marks current CS:IP line containing MOV.
	foundCur := false
	for _, ln := range strings.Split(v, "\n") {
		if strings.Contains(ln, ">") && strings.Contains(ln, "0200:0000") {
			foundCur = true
		}
	}
	if !foundCur {
		t.Fatalf("current CS:IP line not marked with '>' in code view")
	}

	// B Run to breakpoint prompt.
	nm, _ = m.Update(keyRunes("b"))
	m = nm.(tuiModel)
	if m.inMode != inputBP {
		t.Fatal("B did not enter inputBP mode")
	}
	m.inBuf = "0200:0006"
	nm, bpCmd := m.Update(keySpecial(tea.KeyEnter))
	m = nm.(tuiModel)
	if bpCmd == nil || m.inMode != inputNone {
		t.Fatal("Enter on bp prompt did not issue RunTo command")
	}
	nm, pollCmd := m.Update(bpCmd())
	m = nm.(tuiModel)
	if !m.running || !m.runTo || pollCmd == nil || dev.runToCount != 1 || dev.runToSeg != 0x0200 || dev.runToOff != 0x0006 {
		t.Fatalf("RunTo state mismatch: running=%v bp=%04X:%04X count=%d", m.running, dev.runToSeg, dev.runToOff, dev.runToCount)
	}
	// Stop and verify '*' breakpoint marker on 0200:0006 line in code tab.
	nm, stopCmd := m.Update(keyRunes("x"))
	m = nm.(tuiModel)
	nm, _ = m.Update(stopCmd())
	m = nm.(tuiModel)
	m.codeMem = dev.mem[LinearAddr(0x0200, 0) : LinearAddr(0x0200, 0)+256]
	m.regs.CS, m.regs.IP = 0x0200, 0x0000
	m.tab = tabCode
	starFound := false
	for _, ln := range strings.Split(m.View(), "\n") {
		if strings.Contains(ln, "*") && strings.Contains(ln, "0200:0006") {
			starFound = true
		}
	}
	if !starFound {
		t.Fatal("active breakpoint line missing '*' marker")
	}

	// Memory scroll with Down and PgDn.
	m.tab = tabMem
	startSeg, startOff := m.memSeg, m.memOff
	nm, scrollCmd := m.Update(keySpecial(tea.KeyDown))
	m = nm.(tuiModel)
	if scrollCmd == nil || LinearAddr(m.memSeg, m.memOff) != LinearAddr(startSeg, startOff)+16 {
		t.Fatalf("Down did not advance mem view by 16: %04X:%04X", m.memSeg, m.memOff)
	}
	nm, _ = m.Update(scrollCmd())
	m = nm.(tuiModel)
	if m.busy {
		t.Fatal("mem scroll left model busy")
	}

	// G jump.
	nm, _ = m.Update(keyRunes("g"))
	m = nm.(tuiModel)
	if m.inMode != inputGoto {
		t.Fatal("G did not open inputGoto")
	}
	m.inBuf = "0400:1000"
	nm, gotoCmd := m.Update(keySpecial(tea.KeyEnter))
	m = nm.(tuiModel)
	nm, _ = m.Update(gotoCmd())
	m = nm.(tuiModel)
	if m.memSeg != 0x0400 || m.memOff != 0x1000 {
		t.Fatalf("G jump did not move memory view: %04X:%04X", m.memSeg, m.memOff)
	}

	// E poke byte.
	nm, _ = m.Update(keyRunes("e"))
	m = nm.(tuiModel)
	if m.inMode != inputPoke {
		t.Fatal("E did not open inputPoke")
	}
	m.inBuf = "0400:1000 7F"
	nm, pokeCmd := m.Update(keySpecial(tea.KeyEnter))
	m = nm.(tuiModel)
	nm, afterPokeCmd := m.Update(pokeCmd())
	m = nm.(tuiModel)
	if afterPokeCmd == nil {
		t.Fatal("poke completion did not refresh state")
	}
	nm, _ = m.Update(afterPokeCmd())
	m = nm.(tuiModel)
	if got := dev.mem[LinearAddr(0x0400, 0x1000)]; got != 0x7F {
		t.Fatalf("poke wrote %02X, want 7F", got)
	}

	// 0 soft reset.
	m.console = []byte("stale")
	nm, resetCmd := m.Update(keyRunes("0"))
	m = nm.(tuiModel)
	nm, _ = m.Update(resetCmd())
	m = nm.(tuiModel)
	if dev.resetCount != 1 || len(m.console) != 0 {
		t.Fatalf("soft reset failed: resetCount=%d consoleLen=%d", dev.resetCount, len(m.console))
	}
}

func TestTUIConsoleInputMode(t *testing.T) {
	dev := newMockDevice("COM7")
	m := newTUIModel(dev)
	m.width, m.height = 120, 32
	m.tab = tabConsole
	m.running = true
	m.runStart = time.Now()

	// Enter enters console input mode instead of typing into buffer.
	nm, _ := m.Update(keySpecial(tea.KeyEnter))
	m = nm.(tuiModel)
	if !m.consoleIn {
		t.Fatal("Enter on running console tab did not enter input mode")
	}
	for _, r := range []string{"h", "i"} {
		nm, _ = m.Update(keyRunes(r))
		m = nm.(tuiModel)
	}
	if m.consoleInBuf != "hi" {
		t.Fatalf("consoleInBuf = %q, want hi", m.consoleInBuf)
	}
	nm, sendCmd := m.Update(keySpecial(tea.KeyEnter))
	m = nm.(tuiModel)
	if sendCmd == nil {
		t.Fatal("expected WriteConsole command")
	}
	nm, _ = m.Update(sendCmd())
	m = nm.(tuiModel)
	if string(dev.consoleIn) != "hi\r" {
		t.Fatalf("WriteConsole got %q, want %q", string(dev.consoleIn), "hi\\r")
	}

	// Esc leaves console input mode; Q then quits.
	nm, _ = m.Update(keySpecial(tea.KeyEsc))
	m = nm.(tuiModel)
	if m.consoleIn {
		t.Fatal("Esc did not exit console input mode")
	}
	_, quitCmd := m.Update(keyRunes("q"))
	if quitCmd == nil {
		t.Fatal("Q did not return quit command")
	}
	if msg := quitCmd(); msg != tea.Quit() {
		t.Fatalf("quit command returned %v, want tea.Quit", msg)
	}
}

func TestTUILoadBinAndTabCompletion(t *testing.T) {
	dir := t.TempDir()
	binPath := filepath.Join(dir, "demo.bin")
	prog := []byte{0xB8, 0x2A, 0x00, 0xCD, 0x20, 0x90, 0x90}
	if err := os.WriteFile(binPath, prog, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.txt"), []byte("ignore"), 0600); err != nil {
		t.Fatal(err)
	}

	dev := newMockDevice("COM4")
	m := newTUIModel(dev)
	m.width, m.height = 120, 32

	// L opens load prompt and Tab completes demo.bin.
	nm, _ := m.Update(keyRunes("l"))
	m = nm.(tuiModel)
	if m.inMode != inputLoad {
		t.Fatal("L did not enter inputLoad")
	}
	m.inBuf = filepath.Join(dir, "de")
	m.refreshCandidates()
	if len(m.cands) != 1 || m.cands[0].IsDir {
		t.Fatalf("candidates = %+v, want demo.bin", m.cands)
	}
	nm, _ = m.Update(keySpecial(tea.KeyTab))
	m = nm.(tuiModel)
	if m.inBuf != binPath {
		t.Fatalf("Tab completion set inBuf=%q, want %q", m.inBuf, binPath)
	}
	if !strings.Contains(m.View(), filepath.Base(binPath)) {
		t.Fatal("input footer does not render typed path")
	}

	nm, loadCmd := m.Update(keySpecial(tea.KeyEnter))
	m = nm.(tuiModel)
	if !m.busy || loadCmd == nil {
		t.Fatal("Enter did not start async load")
	}
	nm, _ = m.Update(loadCmd())
	m = nm.(tuiModel)
	if m.busy || m.loadedPath != binPath {
		t.Fatalf("load failed: busy=%v loaded=%q msg=%s", m.busy, m.loadedPath, m.msg)
	}
	got := dev.mem[LinearAddr(DefaultLoadSeg, 0) : LinearAddr(DefaultLoadSeg, 0)+uint32(len(prog))]
	if !bytes.Equal(got, prog) {
		t.Fatalf("loaded bytes in mock memory = % X, want % X", got, prog)
	}
	entry := fmt.Sprintf("%04X:%04X", m.regs.CS, m.regs.IP)
	wantEntry := fmt.Sprintf("%04X:0000", DefaultLoadSeg)
	if entry != wantEntry {
		t.Fatalf("expected entry %s for raw bin, got %s", wantEntry, entry)
	}
}

func TestToolbarMouseClick(t *testing.T) {
	dev := newMockDevice("COM2")
	m := newTUIModel(dev)
	m.width, m.height = 120, 32

	var refreshBtn *actionBtn
	for i := range m.buttons {
		if m.buttons[i].id == "refresh" {
			refreshBtn = &m.buttons[i]
			break
		}
	}
	if refreshBtn == nil {
		t.Fatal("refresh button missing from toolbar")
	}
	nm, cmd := m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, Y: toolbarRow, X: (refreshBtn.x1 + refreshBtn.x2) / 2})
	m = nm.(tuiModel)
	if !m.busy || cmd == nil {
		t.Fatal("clicking M toolbar button did not trigger refresh")
	}
	nm, _ = m.Update(cmd())
	m = nm.(tuiModel)
	if m.busy || !m.hasRegs {
		t.Fatal("toolbar refresh did not complete cleanly")
	}
}

func TestNoEmojiInUIStrings(t *testing.T) {
	dev := newMockDevice("COM3")
	m := newTUIModel(dev)
	m.width, m.height = 120, 32
	for tab := tabCode; tab <= tabConsole; tab++ {
		m.tab = tab
		for _, r := range m.View() {
			if (r >= 0x1F000 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x27BF) {
				t.Fatalf("emoji codepoint U+%X found in tab %d view", r, tab)
			}
		}
	}
}

func TestTUIVirtualMatrixStream(t *testing.T) {
	dev := newMockDevice("COM8")
	m := newTUIModel(dev)
	m.running = true

	// Build a valid ~M frame where row 0 = 0x00FF and row 15 = 0xAA55.
	var hexRows strings.Builder
	hexRows.WriteString("~M")
	for r := range 16 {
		switch r {
		case 0:
			hexRows.WriteString("00FF")
		case 15:
			hexRows.WriteString("AA55")
		default:
			hexRows.WriteString("0000")
		}
	}
	hexRows.WriteString("\r\n")
	payload := "HELLO\r\n" + hexRows.String() + "WORLD\r\n"

	// Feed in awkward chunks to test streaming reassembly.
	for i := 0; i < len(payload); i += 7 {
		end := i + 7
		if end > len(payload) {
			end = len(payload)
		}
		m.appendConsole([]byte(payload[i:end]))
	}

	if m.matrixCount != 1 {
		t.Fatalf("matrixCount = %d, want 1", m.matrixCount)
	}
	if m.matrixFrame[0] != 0x00FF || m.matrixFrame[15] != 0xAA55 {
		t.Fatalf("unexpected matrixFrame: row0=%04X row15=%04X", m.matrixFrame[0], m.matrixFrame[15])
	}
	if m.tab != tabMatrix {
		t.Fatalf("expected auto-switch to tabMatrix, got %v", m.tab)
	}
	if strings.Contains(string(m.console), "~M") {
		t.Fatalf("matrix frame leaked into console: %q", string(m.console))
	}
	if !strings.Contains(string(m.console), "HELLO") || !strings.Contains(string(m.console), "WORLD") {
		t.Fatalf("console lost plain text: %q", string(m.console))
	}
	view := m.View()
	if !strings.Contains(view, "16x16 虚拟点阵") || !strings.Contains(view, "● ") {
		t.Fatalf("matrix view missing expected LED glyphs")
	}
}
