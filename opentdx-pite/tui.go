package main

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"time"

	"opentdxpite/disasm"
	"opentdxpite/mz"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type inputMode int

const (
	inputNone inputMode = iota
	inputLoad
	inputBP
	inputGoto
	inputPoke
	inputMidi
)

type rightTab int

const (
	tabCode rightTab = iota
	tabMem
	tabConsole
	tabMatrix
	tabPiano
)

const (
	leftColWidth  = 30 // lipgloss Width parameter (incl. horizontal padding, excl. border)
	outerLeftW    = leftColWidth + 2
	toolbarRow    = 1
	bodyTopRow    = 2
	stackBytes    = 16
	codeReadSize  = 256
	maxConsoleLog = 32 * 1024
)

type tuiStateMsg struct {
	label string
	regs  Regs
	code  []byte
	mem   []byte
	stack []byte
	err   error
}

type tuiMemMsg struct {
	seg uint16
	off uint16
	mem []byte
	err error
}

type tuiRunStartMsg struct {
	runTo bool
	err   error
}

type tuiConsoleMsg struct {
	data []byte
	err  error
}

type tuiLoadDoneMsg struct {
	path string
	img  *mz.Image
	regs Regs
	code []byte
	mem  []byte
	stk  []byte
	err  error
}

type tuiPokeDoneMsg struct {
	seg  uint16
	off  uint16
	data []byte
	err  error
}

type tuiConsoleSentMsg struct {
	n   int
	err error
}

type tuiPianoAutoOffMsg struct {
	seq uint64
}

type tuiMidiTickMsg struct{}

type actionBtn struct {
	id    string
	label string
	key   string
	x1    int
	x2    int
}

type tabSpan struct {
	tab    rightTab
	x1, x2 int // screen X coordinates (inclusive)
}

type tuiModel struct {
	dev Device

	regs    Regs
	prev    Regs
	hasRegs bool
	hasPrev bool
	diff    map[string]bool
	stack   []byte
	codeMem []byte
	mem     []byte
	memSeg  uint16
	memOff  uint16

	bpSeg uint16
	bpOff uint16
	hasBP bool

	loadedPath string
	loadedFmt  string

	tab          rightTab
	running      bool
	runTo        bool
	runStart     time.Time
	connected    bool
	busy         bool
	msg          string
	console      []byte
	conScroll    int // lines scrolled up from bottom (0 = follow tail)
	consoleIn    bool
	consoleInBuf string

	// Virtual 16x16 LED matrix fed by "~M<64 hex>\r\n" serial frames.
	matrixFrame    [16]uint16
	matrixCount    uint64
	matrixFPS      float64
	matrixWinStart time.Time
	matrixWinCount uint64
	inMatrixLine   bool
	matrixLine     []byte

	// PC QWERTY Piano & live MIDI streamer (pairs with SYNTH.EXE on 8086).
	pianoActive  bool
	pianoLayout  int // 0=DAW 2-oct, 1=Jianpu 3x7 (Genshin), 2=VirtualPiano 36-key
	pianoOct     int // base octave 2..5 (default 4 => C4..E5)
	pianoFX      int // 0=FC Vibrato, 1=FC Octave Arp, 2=Raw
	pianoAutoOff bool
	pianoNote    int // -1 = silent, 36..95 = MIDI note
	pianoSeq     uint64
	midiTimeline *MidiTimeline
	midiPlaying  bool
	midiStart    time.Time
	midiIdx      int

	inMode    inputMode
	inBuf     string
	cands     []pathCandidate
	candIdx   int
	tabActive bool

	width   int
	height  int
	buttons []actionBtn
}

var (
	styleTopBar = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("255")).
			Background(lipgloss.Color("24"))

	styleTopSep = lipgloss.NewStyle().
			Foreground(lipgloss.Color("110")).
			Background(lipgloss.Color("24"))

	styleToolbarBg = lipgloss.NewStyle().
			Background(lipgloss.Color("236")).
			Foreground(lipgloss.Color("252"))

	styleBtnKey = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("81")).
			Background(lipgloss.Color("239"))

	styleBtnLabel = lipgloss.NewStyle().
			Foreground(lipgloss.Color("255")).
			Background(lipgloss.Color("239"))

	styleBtnDisabled = lipgloss.NewStyle().
				Foreground(lipgloss.Color("242")).
				Background(lipgloss.Color("237"))

	stylePanel = lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color("240")).
			Padding(0, 1)

	styleSection = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("75"))

	styleTabActive = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("16")).
			Background(lipgloss.Color("75")).
			Padding(0, 1)

	styleTabInactive = lipgloss.NewStyle().
				Foreground(lipgloss.Color("250")).
				Background(lipgloss.Color("238")).
				Padding(0, 1)

	styleDim     = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	styleChanged = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("220"))
	stylePC      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("51"))
	styleCurLine = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81"))

	styleHalt = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("16")).Background(lipgloss.Color("42")).Padding(0, 1)
	styleRun  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("16")).Background(lipgloss.Color("214")).Padding(0, 1)
	styleDisc = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("255")).Background(lipgloss.Color("160")).Padding(0, 1)

	styleErr       = lipgloss.NewStyle().Foreground(lipgloss.Color("203")).Background(lipgloss.Color("235"))
	styleFooter    = lipgloss.NewStyle().Background(lipgloss.Color("235")).Foreground(lipgloss.Color("252"))
	styleFooterDim = lipgloss.NewStyle().Background(lipgloss.Color("235")).Foreground(lipgloss.Color("244"))
	styleInput     = lipgloss.NewStyle().Background(lipgloss.Color("24")).Foreground(lipgloss.Color("255"))
	styleGhost     = lipgloss.NewStyle().Background(lipgloss.Color("24")).Foreground(lipgloss.Color("110"))
	styleInputHint = lipgloss.NewStyle().Background(lipgloss.Color("24")).Foreground(lipgloss.Color("153"))
	styleLedOn     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("196"))
	styleLedOff    = lipgloss.NewStyle().Foreground(lipgloss.Color("238"))
	styleKeyWhite  = lipgloss.NewStyle().Foreground(lipgloss.Color("16")).Background(lipgloss.Color("255"))
	styleKeyBlack  = lipgloss.NewStyle().Foreground(lipgloss.Color("255")).Background(lipgloss.Color("235"))
	styleKeyActive = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("16")).Background(lipgloss.Color("81"))
)

func newTUIModel(dev Device) tuiModel {
	m := tuiModel{
		dev:          dev,
		connected:    true,
		memSeg:       DefaultLoadSeg,
		memOff:       0,
		diff:         map[string]bool{},
		width:        120,
		height:       32,
		pianoOct:     4,
		pianoAutoOff: true,
		pianoNote:    -1,
		msg:          "就绪。S 单步, R 运行, L 装载 .exe/.bin",
	}
	m.buildButtons()
	return m
}

func (m *tuiModel) buildButtons() {
	defs := []struct{ id, key, label string }{
		{"step", "S", "单步"},
		{"run", "R", "运行"},
		{"stop", "X", "停止"},
		{"bp", "B", "断点"},
		{"load", "L", "装载"},
		{"goto", "G", "跳转"},
		{"poke", "E", "改字节"},
		{"refresh", "M", "刷新"},
		{"reset", "0", "复位"},
		{"quit", "Q", "退出"},
	}
	m.buttons = make([]actionBtn, 0, len(defs))
	x := 1
	for _, d := range defs {
		text := fmt.Sprintf(" %s %s ", d.key, d.label)
		w := lipgloss.Width(text)
		m.buttons = append(m.buttons, actionBtn{
			id: d.id, key: d.key, label: d.label,
			x1: x, x2: x + w - 1,
		})
		x += w + 1
	}
}

func (m tuiModel) Init() tea.Cmd {
	seg, off, visRows := m.memSeg, m.memOff, m.memVisibleRows()
	dev := m.dev
	return func() tea.Msg {
		return readHaltedState(dev, "Init", seg, off, visRows)
	}
}

func readHaltedState(dev Device, label string, memSeg, memOff uint16, visRows int) tea.Msg {
	r, err := dev.ReadRegs()
	if err != nil {
		return tuiStateMsg{label: label, err: err}
	}
	code, err := dev.ReadMem(r.CS, r.IP, codeReadSize)
	if err != nil {
		return tuiStateMsg{label: label, err: err}
	}
	memLen := visRows * 16
	if memLen < 16 {
		memLen = 16
	}
	mem, err := dev.ReadMem(memSeg, memOff, memLen)
	if err != nil {
		return tuiStateMsg{label: label, err: err}
	}
	stk, err := dev.ReadMem(r.SS, r.SP, stackBytes)
	if err != nil {
		return tuiStateMsg{label: label, err: err}
	}
	return tuiStateMsg{label: label, regs: r, code: code, mem: mem, stack: stk}
}

func pollConsoleCmd(dev Device) tea.Cmd {
	return func() tea.Msg {
		time.Sleep(25 * time.Millisecond)
		data, err := dev.ReadConsole(15 * time.Millisecond)
		return tuiConsoleMsg{data: data, err: err}
	}
}

func (m tuiModel) memVisibleRows() int {
	h := m.bodyInnerH() - 4
	if h < 2 {
		return 2
	}
	if h > 64 {
		return 64
	}
	return h
}

func (m tuiModel) bodyInnerH() int {
	h := m.height - 5
	if h < 12 {
		return 12
	}
	return h
}

func (m tuiModel) rightWidthParam() int {
	// Outer width of right panel = rightWidthParam + 2; gap between panels = 1.
	return m.width - outerLeftW - 3
}

func (m tuiModel) rightInnerTextW() int {
	w := m.rightWidthParam() - 2 // subtract horizontal padding
	if w < 20 {
		return 20
	}
	return w
}

func (m *tuiModel) applyRegs(r Regs) {
	if m.hasRegs {
		m.prev = m.regs
		m.hasPrev = true
		m.diff = r.Diff(m.prev)
	} else {
		m.diff = map[string]bool{}
	}
	m.regs = r
	m.hasRegs = true
}

func (m tuiModel) triggerAction(id string) (tea.Model, tea.Cmd) {
	switch id {
	case "quit":
		return m, tea.Quit
	case "step":
		if m.busy || m.running {
			return m, nil
		}
		m.busy = true
		m.msg = "单步执行中..."
		seg, off, visRows := m.memSeg, m.memOff, m.memVisibleRows()
		dev := m.dev
		return m, func() tea.Msg {
			if _, _, err := dev.Step(); err != nil {
				return tuiStateMsg{label: "Step", err: err}
			}
			return readHaltedState(dev, "Step", seg, off, visRows)
		}
	case "run":
		if m.busy || m.running {
			return m, nil
		}
		m.busy = true
		m.msg = "启动连续运行..."
		dev := m.dev
		return m, func() tea.Msg {
			return tuiRunStartMsg{runTo: false, err: dev.Run()}
		}
	case "stop":
		if m.busy {
			return m, nil
		}
		m.busy = true
		m.msg = "发送 Ctrl-C 停止并刷新..."
		seg, off, visRows := m.memSeg, m.memOff, m.memVisibleRows()
		dev := m.dev
		return m, func() tea.Msg {
			if err := dev.Stop(); err != nil {
				return tuiStateMsg{label: "Stop", err: err}
			}
			return readHaltedState(dev, "Stop", seg, off, visRows)
		}
	case "bp":
		if m.busy || m.running {
			return m, nil
		}
		m.inMode = inputBP
		if m.hasBP {
			m.inBuf = fmt.Sprintf("%04X:%04X", m.bpSeg, m.bpOff)
		} else {
			m.inBuf = fmt.Sprintf("%04X:%04X", m.regs.CS, m.regs.IP)
		}
		m.msg = "运行到断点 (SSSS:OOOO):"
		return m, nil
	case "load":
		if m.busy || m.running {
			return m, nil
		}
		m.inMode = inputLoad
		m.inBuf = ""
		m.refreshCandidates()
		m.msg = "装载文件 (.exe/.bin):"
		return m, nil
	case "goto":
		if m.busy || m.running {
			return m, nil
		}
		m.inMode = inputGoto
		m.inBuf = fmt.Sprintf("%04X:%04X", m.memSeg, m.memOff)
		m.tab = tabMem
		m.msg = "内存跳转 (SSSS:OOOO):"
		return m, nil
	case "poke":
		if m.busy || m.running {
			return m, nil
		}
		m.inMode = inputPoke
		m.inBuf = ""
		m.msg = fmt.Sprintf("改字节 (默认 %04X:%04X, 格式 SSSS:OOOO XX):", m.memSeg, m.memOff)
		return m, nil
	case "refresh":
		if m.busy || m.running {
			return m, nil
		}
		m.busy = true
		m.msg = "刷新寄存器、代码、内存与栈..."
		seg, off, visRows := m.memSeg, m.memOff, m.memVisibleRows()
		dev := m.dev
		return m, func() tea.Msg {
			return readHaltedState(dev, "Refresh", seg, off, visRows)
		}
	case "reset":
		if m.busy {
			return m, nil
		}
		m.busy = true
		m.msg = "软复位监控程序..."
		seg, off, visRows := m.memSeg, m.memOff, m.memVisibleRows()
		dev := m.dev
		return m, func() tea.Msg {
			if err := dev.Reset(); err != nil {
				return tuiStateMsg{label: "Reset", err: err}
			}
			return readHaltedState(dev, "Reset", seg, off, visRows)
		}
	}
	return m, nil
}

func (m *tuiModel) refreshCandidates() {
	if m.inMode != inputLoad && m.inMode != inputMidi {
		m.cands = nil
		m.candIdx = 0
		return
	}
	m.cands = listPathCandidates(m.inBuf, 6)
	if m.candIdx >= len(m.cands) {
		m.candIdx = 0
	}
}

func parseMatrixFrameLine(line []byte) ([16]uint16, bool) {
	var frame [16]uint16
	if len(line) != 66 || line[0] != '~' || line[1] != 'M' {
		return frame, false
	}
	var raw [32]byte
	if _, err := hex.Decode(raw[:], line[2:]); err != nil {
		return frame, false
	}
	for r := range 16 {
		frame[r] = binary.BigEndian.Uint16(raw[r*2:])
	}
	return frame, true
}

func (m *tuiModel) appendConsole(data []byte) {
	if len(data) == 0 {
		return
	}
	var plain []byte
	for _, b := range data {
		if !m.inMatrixLine {
			if b == '~' {
				m.inMatrixLine = true
				m.matrixLine = append(m.matrixLine[:0], b)
			} else {
				plain = append(plain, b)
			}
			continue
		}
		if b == '\r' {
			continue
		}
		if b == '\n' {
			if frame, ok := parseMatrixFrameLine(m.matrixLine); ok {
				m.matrixFrame = frame
				m.matrixCount++
				now := time.Now()
				if m.matrixWinStart.IsZero() {
					m.matrixWinStart = now
					m.matrixWinCount = 1
				} else {
					m.matrixWinCount++
					if elapsed := now.Sub(m.matrixWinStart); elapsed >= 500*time.Millisecond {
						m.matrixFPS = float64(m.matrixWinCount) / elapsed.Seconds()
						m.matrixWinStart = now
						m.matrixWinCount = 0
					}
				}
				if m.matrixCount == 1 {
					m.tab = tabMatrix
				}
			} else {
				plain = append(plain, m.matrixLine...)
				plain = append(plain, '\n')
			}
			m.matrixLine = m.matrixLine[:0]
			m.inMatrixLine = false
			continue
		}
		if len(m.matrixLine) < 72 {
			m.matrixLine = append(m.matrixLine, b)
		} else {
			plain = append(plain, m.matrixLine...)
			plain = append(plain, b)
			m.matrixLine = m.matrixLine[:0]
			m.inMatrixLine = false
		}
	}
	if len(plain) == 0 {
		return
	}
	m.console = append(m.console, plain...)
	if len(m.console) > maxConsoleLog {
		m.console = append([]byte(nil), m.console[len(m.console)-maxConsoleLog:]...)
	}
	m.conScroll = 0
}

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tuiStateMsg:
		m.busy = false
		if msg.err != nil {
			if msg.label == "Stop" {
				m.running = false
			}
			m.connected = false
			m.msg = msg.label + " 失败: " + msg.err.Error()
			return m, nil
		}
		m.running = false
		m.runTo = false
		m.midiPlaying = false
		m.pianoActive = false
		m.pianoNote = -1
		m.connected = true
		m.applyRegs(msg.regs)
		m.codeMem = msg.code
		m.mem = msg.mem
		m.stack = msg.stack
		if msg.label == "Reset" {
			m.console = nil
			m.conScroll = 0
			m.matrixFrame = [16]uint16{}
			m.matrixCount = 0
			m.matrixFPS = 0
			m.matrixWinStart = time.Time{}
			m.matrixWinCount = 0
			m.inMatrixLine = false
			m.matrixLine = m.matrixLine[:0]
		}
		m.msg = fmt.Sprintf("%s 完成  CS:IP=%04X:%04X  SP=%04X", msg.label, m.regs.CS, m.regs.IP, m.regs.SP)
		return m, nil

	case tuiMemMsg:
		m.busy = false
		if msg.err != nil {
			m.msg = "ReadMem 失败: " + msg.err.Error()
			return m, nil
		}
		if msg.seg == m.memSeg && msg.off == m.memOff {
			m.mem = msg.mem
		}
		m.msg = fmt.Sprintf("内存视图 %04X:%04X", m.memSeg, m.memOff)
		return m, nil

	case tuiRunStartMsg:
		m.busy = false
		if msg.err != nil {
			m.connected = false
			m.msg = "启动运行失败: " + msg.err.Error()
			return m, nil
		}
		m.running = true
		m.runTo = msg.runTo
		m.runStart = time.Now()
		if msg.runTo {
			m.msg = fmt.Sprintf("运行到断点 %04X:%04X 中 (X 停止并同步)...", m.bpSeg, m.bpOff)
		} else {
			m.msg = "连续运行中 (X 停止并同步, 控制台页可直接输入)..."
		}
		return m, pollConsoleCmd(m.dev)

	case tuiConsoleMsg:
		if !m.running {
			return m, nil
		}
		if msg.err == nil {
			m.appendConsole(msg.data)
		}
		return m, pollConsoleCmd(m.dev)

	case tuiLoadDoneMsg:
		m.busy = false
		if msg.err != nil {
			m.msg = "装载失败: " + msg.err.Error()
			return m, nil
		}
		m.loadedPath = msg.path
		m.loadedFmt = msg.img.Format
		m.applyRegs(msg.regs)
		m.codeMem = msg.code
		m.mem = msg.mem
		m.stack = msg.stk
		m.running = false
		m.connected = true
		m.memSeg = msg.img.BaseSeg
		m.memOff = 0
		m.msg = fmt.Sprintf("已装载 %s (%s, %d 字节, 重定位 %d 处), 入口 %04X:%04X。按 R 运行。",
			msg.path, msg.img.Format, len(msg.img.Data), msg.img.RelocCount, msg.img.EntryCS, msg.img.EntryIP)
		m.tab = tabCode
		return m, nil

	case tuiPokeDoneMsg:
		if msg.err != nil {
			m.busy = false
			m.msg = "写入内存失败: " + msg.err.Error()
			return m, nil
		}
		seg, off, visRows := m.memSeg, m.memOff, m.memVisibleRows()
		m.msg = fmt.Sprintf("已写入 %04X:%04X (%d 字节)", msg.seg, msg.off, len(msg.data))
		dev := m.dev
		return m, func() tea.Msg {
			return readHaltedState(dev, "Poke", seg, off, visRows)
		}

	case tuiConsoleSentMsg:
		if msg.err != nil {
			m.msg = "串口输入发送失败: " + msg.err.Error()
		}
		return m, nil

	case tuiPianoAutoOffMsg:
		if m.running && m.pianoAutoOff && !m.midiPlaying && m.pianoSeq == msg.seq && m.pianoNote >= 0 {
			m.pianoNote = -1
			dev := m.dev
			return m, func() tea.Msg {
				err := dev.WriteConsole([]byte{' '})
				return tuiConsoleSentMsg{n: 1, err: err}
			}
		}
		return m, nil

	case tuiMidiTickMsg:
		if !m.running || !m.midiPlaying || m.midiTimeline == nil {
			m.midiPlaying = false
			return m, nil
		}
		elapsed := time.Since(m.midiStart)
		var toSend []byte
		for m.midiIdx < len(m.midiTimeline.Events) && m.midiTimeline.Events[m.midiIdx].At <= elapsed {
			ev := m.midiTimeline.Events[m.midiIdx]
			m.midiIdx++
			if ev.Note < 0 {
				m.pianoNote = -1
				toSend = append(toSend, ' ')
			} else if ev.Note >= 36 && ev.Note <= 95 {
				m.pianoNote = ev.Note
				toSend = append(toSend, byte(0x40+(ev.Note-36)))
			}
		}
		var cmds []tea.Cmd
		if len(toSend) > 0 {
			dev := m.dev
			payload := toSend
			cmds = append(cmds, func() tea.Msg {
				err := dev.WriteConsole(payload)
				return tuiConsoleSentMsg{n: len(payload), err: err}
			})
		}
		if m.midiIdx >= len(m.midiTimeline.Events) {
			m.midiPlaying = false
			m.pianoNote = -1
			m.msg = "MIDI 播放完成。"
			dev := m.dev
			cmds = append(cmds, func() tea.Msg {
				err := dev.WriteConsole([]byte{' '})
				return tuiConsoleSentMsg{n: 1, err: err}
			})
			return m, tea.Batch(cmds...)
		}
		cmds = append(cmds, midiTickCmd())
		return m, tea.Batch(cmds...)

	case tea.MouseMsg:
		return m.handleMouse(msg)

	case tea.KeyMsg:
		if m.inMode != inputNone {
			return m.handleInputKey(msg)
		}
		if m.tab == tabConsole && m.running && m.consoleIn {
			return m.handleConsoleInputKey(msg)
		}
		if m.tab == tabPiano && m.running && m.pianoActive {
			return m.handlePianoKey(msg)
		}

		// Drag-and-drop or multi-character file path paste opens Load or MIDI prompt.
		if (msg.Paste || len(msg.Runes) > 3) && !m.busy {
			if dropped, ok := isExistingRegularFile(string(msg.Runes)); ok {
				if m.running && strings.HasSuffix(strings.ToLower(dropped), ".mid") {
					m.tab = tabPiano
					return m.startMidiStream(dropped)
				}
				if !m.running {
					m.inMode = inputLoad
					m.inBuf = dropped
					m.refreshCandidates()
					m.msg = "已识别拖入文件，按 Enter 装载:"
					return m, nil
				}
			}
		}

		switch strings.ToLower(msg.String()) {
		case "ctrl+c":
			if m.running {
				return m.triggerAction("stop")
			}
			return m.triggerAction("quit")
		case "q":
			return m.triggerAction("quit")
		case "1":
			m.tab = tabCode
		case "2":
			m.tab = tabMem
		case "3":
			m.tab = tabConsole
		case "4":
			m.tab = tabMatrix
		case "5":
			m.tab = tabPiano
			if m.running {
				m.pianoActive = true
				m.msg = "弹奏模式已激活: Z~M / Q~P 弹奏, [/] 切八度, / 播MIDI, Esc 退出"
			}
		case "tab":
			m.tab = (m.tab + 1) % 5
		case "s":
			return m.triggerAction("step")
		case "r":
			return m.triggerAction("run")
		case "x":
			return m.triggerAction("stop")
		case "b":
			return m.triggerAction("bp")
		case "l":
			return m.triggerAction("load")
		case "g":
			return m.triggerAction("goto")
		case "e":
			return m.triggerAction("poke")
		case "m":
			return m.triggerAction("refresh")
		case "0":
			return m.triggerAction("reset")
		case "up", "down", "pgup", "pgdown":
			return m.handleScrollKey(msg.String())
		case "enter", "i":
			if m.tab == tabConsole && m.running {
				m.consoleIn = true
				m.consoleInBuf = ""
				m.msg = "控制台输入模式: 输入后 Enter 发送, Esc 退出输入"
			} else if m.tab == tabPiano && m.running {
				m.pianoActive = true
				m.msg = "弹奏模式已激活: Z~M / Q~P 弹奏, [/] 切八度, / 播MIDI, Esc 退出"
			}
		case "o", "/":
			if m.tab == tabPiano && m.running {
				m.inMode = inputMidi
				m.inBuf = ""
				m.refreshCandidates()
				m.msg = "直播 MIDI 文件 (.mid):"
			}
		}
	}
	return m, nil
}

func (m tuiModel) handleScrollKey(key string) (tea.Model, tea.Cmd) {
	switch m.tab {
	case tabMem:
		if m.busy || m.running {
			return m, nil
		}
		var delta int
		switch strings.ToLower(key) {
		case "up":
			delta = -16
		case "down":
			delta = 16
		case "pgup":
			delta = -m.memVisibleRows() * 16
		case "pgdown":
			delta = m.memVisibleRows() * 16
		}
		lin := int64(LinearAddr(m.memSeg, m.memOff)) + int64(delta)
		if lin < 0 {
			lin = 0
		}
		if lin > 0xFFFFF {
			lin = 0xFFFFF
		}
		lin = (lin / 16) * 16
		m.memSeg, m.memOff = LinearToSegOff(uint32(lin))
		seg, off, n := m.memSeg, m.memOff, m.memVisibleRows()*16
		m.busy = true
		dev := m.dev
		return m, func() tea.Msg {
			data, err := dev.ReadMem(seg, off, n)
			return tuiMemMsg{seg: seg, off: off, mem: data, err: err}
		}
	case tabConsole:
		switch strings.ToLower(key) {
		case "up":
			m.conScroll++
		case "down":
			if m.conScroll > 0 {
				m.conScroll--
			}
		case "pgup":
			m.conScroll += m.bodyInnerH() / 2
		case "pgdown":
			m.conScroll -= m.bodyInnerH() / 2
			if m.conScroll < 0 {
				m.conScroll = 0
			}
		}
	}
	return m, nil
}

func (m tuiModel) tabSpans() []tabSpan {
	innerX := outerLeftW + 1 + 2 // left outer + gap + right border/padding
	x := innerX
	spans := make([]tabSpan, 0, 5)
	for t := tabCode; t <= tabPiano; t++ {
		label := m.tabLabel(t)
		w := lipgloss.Width(label) + 2 // styleTab padding (0, 1)
		spans = append(spans, tabSpan{tab: t, x1: x, x2: x + w - 1})
		x += w + 1
	}
	return spans
}

func (m tuiModel) tabLabel(t rightTab) string {
	switch t {
	case tabCode:
		return "1 代码"
	case tabMem:
		return "2 内存"
	case tabConsole:
		return "3 控制台"
	case tabMatrix:
		return "4 点阵"
	default:
		return "5 弹奏"
	}
}

func (m tuiModel) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.inMode != inputNone {
		return m, nil
	}
	switch msg.Button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		key := "down"
		if msg.Button == tea.MouseButtonWheelUp {
			key = "up"
		}
		return m.handleScrollKey(key)
	case tea.MouseButtonLeft:
		if msg.Action != tea.MouseActionPress {
			return m, nil
		}
		if msg.Y == toolbarRow {
			for _, btn := range m.buttons {
				if msg.X >= btn.x1 && msg.X <= btn.x2 {
					return m.triggerAction(btn.id)
				}
			}
			return m, nil
		}
		if msg.Y == bodyTopRow+1 {
			for _, sp := range m.tabSpans() {
				if msg.X >= sp.x1 && msg.X <= sp.x2 {
					m.tab = sp.tab
					return m, nil
				}
			}
		}
	}
	return m, nil
}

func (m tuiModel) handleInputKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	isPathInput := m.inMode == inputLoad || m.inMode == inputMidi
	switch msg.String() {
	case "esc":
		m.inMode = inputNone
		m.inBuf = ""
		m.cands = nil
		m.candIdx = 0
		m.tabActive = false
		m.msg = "已取消。"
		return m, nil
	case "up":
		if isPathInput && len(m.cands) > 0 {
			m.candIdx = (m.candIdx - 1 + len(m.cands)) % len(m.cands)
			if m.tabActive {
				m.inBuf = m.cands[m.candIdx].Display
			}
			return m, nil
		}
	case "down":
		if isPathInput && len(m.cands) > 0 {
			m.candIdx = (m.candIdx + 1) % len(m.cands)
			if m.tabActive {
				m.inBuf = m.cands[m.candIdx].Display
			}
			return m, nil
		}
	case "tab":
		if isPathInput && len(m.cands) > 0 {
			if !m.tabActive {
				m.tabActive = true
				m.inBuf = m.cands[m.candIdx].Display
			} else {
				m.candIdx = (m.candIdx + 1) % len(m.cands)
				m.inBuf = m.cands[m.candIdx].Display
			}
			if len(m.cands) == 1 && m.cands[0].IsDir {
				m.tabActive = false
				m.refreshCandidates()
			}
			return m, nil
		}
	case "shift+tab":
		if isPathInput && len(m.cands) > 0 {
			m.tabActive = true
			m.candIdx = (m.candIdx - 1 + len(m.cands)) % len(m.cands)
			m.inBuf = m.cands[m.candIdx].Display
			return m, nil
		}
	case "right":
		if isPathInput && len(m.cands) > 0 {
			m.tabActive = false
			m.inBuf = m.cands[m.candIdx].Display
			m.refreshCandidates()
			return m, nil
		}
	case "backspace":
		if len(m.inBuf) > 0 {
			runes := []rune(m.inBuf)
			m.inBuf = string(runes[:len(runes)-1])
			m.tabActive = false
			m.refreshCandidates()
		}
		return m, nil
	case "enter":
		return m.submitInput()
	default:
		if len(msg.Runes) > 0 {
			chunk := string(msg.Runes)
			if isPathInput && (msg.Paste || len(msg.Runes) > 1) {
				m.inBuf += cleanDroppedPath(chunk)
			} else {
				m.inBuf += chunk
			}
			m.tabActive = false
			m.refreshCandidates()
		}
	}
	return m, nil
}

func (m tuiModel) submitInput() (tea.Model, tea.Cmd) {
	val := strings.TrimSpace(m.inBuf)
	mode := m.inMode

	if mode == inputLoad || mode == inputMidi {
		val = cleanDroppedPath(val)
		if val == "" && len(m.cands) > 0 {
			val = m.cands[m.candIdx].Display
		}
		if info, err := os.Stat(val); err == nil && info.IsDir() {
			if !strings.HasSuffix(val, `/`) && !strings.HasSuffix(val, `\`) {
				val += string(os.PathSeparator)
			}
			m.inBuf = val
			m.refreshCandidates()
			return m, nil
		}
	}

	m.inMode = inputNone
	m.inBuf = ""
	m.cands = nil
	m.candIdx = 0
	m.tabActive = false
	if val == "" {
		m.msg = "输入为空，已取消。"
		return m, nil
	}

	switch mode {
	case inputLoad:
		return m.startLoad(val)
	case inputMidi:
		return m.startMidiStream(val)
	case inputBP:
		seg, off, err := ParseSegOff(val, m.regs.CS)
		if err != nil {
			m.msg = "无效断点地址: " + err.Error()
			return m, nil
		}
		m.bpSeg, m.bpOff, m.hasBP = seg, off, true
		m.busy = true
		m.msg = fmt.Sprintf("运行到断点 %04X:%04X...", seg, off)
		dev := m.dev
		return m, func() tea.Msg {
			return tuiRunStartMsg{runTo: true, err: dev.RunTo(seg, off)}
		}
	case inputGoto:
		seg, off, err := ParseSegOff(val, m.memSeg)
		if err != nil {
			m.msg = "无效内存地址: " + err.Error()
			return m, nil
		}
		m.memSeg, m.memOff = seg, off
		m.tab = tabMem
		m.busy = true
		n := m.memVisibleRows() * 16
		dev := m.dev
		return m, func() tea.Msg {
			data, err := dev.ReadMem(seg, off, n)
			return tuiMemMsg{seg: seg, off: off, mem: data, err: err}
		}
	case inputPoke:
		seg, off, data, err := parsePokeSpec(val, m.memSeg, m.memOff)
		if err != nil {
			m.msg = "改字节参数错误: " + err.Error()
			return m, nil
		}
		m.busy = true
		dev := m.dev
		return m, func() tea.Msg {
			err := dev.WriteMem(seg, off, data)
			return tuiPokeDoneMsg{seg: seg, off: off, data: data, err: err}
		}
	}
	return m, nil
}

func parseHexBytes(s string) ([]byte, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "0x", "")
	for _, sep := range []string{" ", "\t", ",", ":", "-"} {
		s = strings.ReplaceAll(s, sep, "")
	}
	if s == "" {
		return nil, fmt.Errorf("empty hex data")
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("invalid hex bytes %q: %w", s, err)
	}
	return b, nil
}

// parsePokeSpec parses "SSSS:OOOO XX" (or "OOOO XX", or bare "XX" for defSeg:defOff).
func parsePokeSpec(s string, defSeg, defOff uint16) (uint16, uint16, []byte, error) {
	fields := strings.Fields(strings.TrimSpace(s))
	switch {
	case len(fields) == 0:
		return 0, 0, nil, fmt.Errorf("missing data")
	case len(fields) == 1:
		data, err := parseHexBytes(fields[0])
		return defSeg, defOff, data, err
	default:
		seg, off, err := ParseSegOff(fields[0], defSeg)
		if err != nil {
			return 0, 0, nil, err
		}
		data, err := parseHexBytes(strings.Join(fields[1:], " "))
		return seg, off, data, err
	}
}

func (m tuiModel) startLoad(path string) (tea.Model, tea.Cmd) {
	m.busy = true
	m.msg = "正在解析并装载 " + path + "..."
	dev := m.dev
	visRows := m.memVisibleRows()
	return m, func() tea.Msg {
		img, err := mz.LoadFile(path, DefaultLoadSeg)
		if err != nil {
			return tuiLoadDoneMsg{path: path, err: err}
		}
		if err := UploadBytes(dev, img.BaseSeg, 0, img.Data, true, nil); err != nil {
			return tuiLoadDoneMsg{path: path, err: err}
		}
		if err := dev.SetEntry(img.EntryCS, img.EntryIP); err != nil {
			return tuiLoadDoneMsg{path: path, err: err}
		}
		r, err := dev.ReadRegs()
		if err != nil {
			return tuiLoadDoneMsg{path: path, err: err}
		}
		// Code view follows the next instruction to execute (the loaded entry point).
		r.CS, r.IP = img.EntryCS, img.EntryIP
		code, err := dev.ReadMem(img.EntryCS, img.EntryIP, codeReadSize)
		if err != nil {
			return tuiLoadDoneMsg{path: path, err: err}
		}
		memLen := visRows * 16
		if memLen < 16 {
			memLen = 16
		}
		mem, err := dev.ReadMem(img.BaseSeg, 0, memLen)
		if err != nil {
			return tuiLoadDoneMsg{path: path, err: err}
		}
		stk, err := dev.ReadMem(r.SS, r.SP, stackBytes)
		if err != nil {
			return tuiLoadDoneMsg{path: path, err: err}
		}
		return tuiLoadDoneMsg{path: path, img: img, regs: r, code: code, mem: mem, stk: stk}
	}
}

func (m tuiModel) handleConsoleInputKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.consoleIn = false
		m.consoleInBuf = ""
		m.msg = "已退出控制台输入模式。"
		return m, nil
	case "ctrl+c":
		return m.triggerAction("stop")
	case "enter":
		data := append([]byte(m.consoleInBuf), '\r')
		m.consoleInBuf = ""
		dev := m.dev
		return m, func() tea.Msg {
			err := dev.WriteConsole(data)
			return tuiConsoleSentMsg{n: len(data), err: err}
		}
	case "backspace":
		if len(m.consoleInBuf) > 0 {
			r := []rune(m.consoleInBuf)
			m.consoleInBuf = string(r[:len(r)-1])
		}
		return m, nil
	default:
		if len(msg.Runes) > 0 {
			for _, r := range msg.Runes {
				if r >= 32 || r == '\t' {
					m.consoleInBuf += string(r)
				}
			}
		}
		return m, nil
	}
}

func (m tuiModel) fmtRegPair(label string, cur uint16) string {
	val := fmt.Sprintf("%04X", cur)
	if m.diff[label] {
		val = styleChanged.Render(val)
	}
	return styleDim.Render(fmt.Sprintf("%-3s", label)) + " " + val
}

func formatElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d", total/60, total%60)
}

func clipLine(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	return ansi.Truncate(s, maxW, "")
}

func normalizeLines(lines []string, maxLines, maxW int) string {
	if len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	out := make([]string, len(lines))
	for i, ln := range lines {
		out[i] = clipLine(ln, maxW)
	}
	return strings.Join(out, "\n")
}

func (m tuiModel) renderTopBar() string {
	var badge string
	switch {
	case !m.connected:
		badge = styleDisc.Render("DISCONNECTED")
	case m.running:
		badge = styleRun.Render("RUNNING")
	default:
		badge = styleHalt.Render("HALTED")
	}
	sep := styleTopSep.Render(" | ")
	left := styleTopBar.Render(" OpenTDX-PITE") + sep +
		styleTopBar.Render(m.dev.PortName()) + " " + badge
	extra := m.loadedPath
	if extra == "" {
		extra = "未装载文件"
	}
	if m.running {
		extra += "  " + formatElapsed(time.Since(m.runStart))
	}
	rightTxt := extra + " "
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(rightTxt)
	if gap < 1 {
		maxRight := m.width - lipgloss.Width(left) - 2
		if maxRight > 4 {
			rightTxt = clipLine(extra, maxRight-2) + " "
		} else {
			rightTxt = ""
		}
		gap = m.width - lipgloss.Width(left) - lipgloss.Width(rightTxt)
		if gap < 0 {
			gap = 0
		}
	}
	return left + styleTopBar.Render(strings.Repeat(" ", gap)) + styleTopBar.Render(rightTxt)
}

func (m tuiModel) buttonEnabled(id string) bool {
	switch id {
	case "quit":
		return true
	case "stop", "reset":
		return !m.busy
	default:
		return !m.busy && !m.running
	}
}

func (m tuiModel) renderToolbar() string {
	var b strings.Builder
	b.WriteString(styleToolbarBg.Render(" "))
	used := 1
	for _, btn := range m.buttons {
		plainW := lipgloss.Width(" " + btn.key + " " + btn.label + " ")
		if used+plainW > m.width {
			break
		}
		var seg string
		if m.buttonEnabled(btn.id) {
			seg = styleBtnKey.Render(" "+btn.key) + styleBtnLabel.Render(" "+btn.label+" ")
		} else {
			seg = styleBtnDisabled.Render(" " + btn.key + " " + btn.label + " ")
		}
		b.WriteString(seg)
		b.WriteString(styleToolbarBg.Render(" "))
		used += plainW + 1
	}
	if pad := m.width - used; pad > 0 {
		b.WriteString(styleToolbarBg.Render(strings.Repeat(" ", pad)))
	}
	return b.String()
}

func (m tuiModel) renderLeftPanel(innerH int) string {
	lines := make([]string, 0, 15)
	lines = append(lines, styleSection.Render("REGISTERS"))
	pairs := [7][2]string{
		{"AX", "BX"}, {"CX", "DX"}, {"SP", "BP"}, {"SI", "DI"},
		{"CS", "IP"}, {"DS", "ES"}, {"SS", "FL"},
	}
	valOf := func(name string) uint16 {
		switch name {
		case "AX":
			return m.regs.AX
		case "BX":
			return m.regs.BX
		case "CX":
			return m.regs.CX
		case "DX":
			return m.regs.DX
		case "SP":
			return m.regs.SP
		case "BP":
			return m.regs.BP
		case "SI":
			return m.regs.SI
		case "DI":
			return m.regs.DI
		case "CS":
			return m.regs.CS
		case "IP":
			return m.regs.IP
		case "DS":
			return m.regs.DS
		case "ES":
			return m.regs.ES
		case "SS":
			return m.regs.SS
		default:
			return m.regs.Flags
		}
	}
	for _, pr := range pairs {
		lines = append(lines, m.fmtRegPair(pr[0], valOf(pr[0]))+"  "+m.fmtRegPair(pr[1], valOf(pr[1])))
	}
	lines = append(lines, styleSection.Render("FLAGS ")+styleDim.Render(fmt.Sprintf("%04X", m.regs.Flags)))
	lines = append(lines, FlagsString(m.regs.Flags))
	lines = append(lines, styleSection.Render(fmt.Sprintf("STACK %04X:%04X", m.regs.SS, m.regs.SP)))
	for i := 0; i < 8; i += 2 {
		w0, w1 := uint16(0), uint16(0)
		if len(m.stack) >= (i+1)*2 {
			w0 = binary.LittleEndian.Uint16(m.stack[i*2:])
		}
		if len(m.stack) >= (i+2)*2 {
			w1 = binary.LittleEndian.Uint16(m.stack[(i+1)*2:])
		}
		leftCell := styleDim.Render(fmt.Sprintf("+%02X ", i*2)) + fmt.Sprintf("%04X", w0)
		rightCell := styleDim.Render(fmt.Sprintf("+%02X ", (i+1)*2)) + fmt.Sprintf("%04X", w1)
		lines = append(lines, leftCell+"  "+rightCell)
	}
	body := normalizeLines(lines, innerH, leftColWidth-2)
	return stylePanel.Width(leftColWidth).Height(innerH).Render(body)
}

func (m tuiModel) renderTabs() string {
	var parts []string
	for t := tabCode; t <= tabPiano; t++ {
		if m.tab == t {
			parts = append(parts, styleTabActive.Render(m.tabLabel(t)))
		} else {
			parts = append(parts, styleTabInactive.Render(m.tabLabel(t)))
		}
	}
	return strings.Join(parts, " ")
}

func (m tuiModel) renderRightPanel(innerH int) string {
	maxW := m.rightInnerTextW()
	maxLines := innerH - 2 // reserve 2 lines for tab bar + separator
	if maxLines < 1 {
		maxLines = 1
	}
	var content []string
	switch m.tab {
	case tabCode:
		content = m.codeLines(maxLines)
	case tabMem:
		content = m.memLines(maxLines, maxW)
	case tabConsole:
		content = m.consoleLines(maxLines)
	case tabMatrix:
		content = m.matrixLines(maxLines)
	default:
		content = m.pianoLines(maxLines)
	}
	fitted := normalizeLines(content, maxLines, maxW)
	rule := styleDim.Render(strings.Repeat("-", minInt(maxW, 40)))
	inner := m.renderTabs() + "\n" + rule + "\n" + fitted
	return stylePanel.Width(m.rightWidthParam()).Height(innerH).Render(inner)
}

func (m tuiModel) matrixLines(maxLines int) []string {
	status := "等待串口 ~M 帧流..."
	if m.matrixCount > 0 {
		status = fmt.Sprintf("帧数: %d   %.1f FPS", m.matrixCount, m.matrixFPS)
	}
	out := make([]string, 0, 20)
	out = append(out, styleSection.Render("16x16 虚拟点阵")+"  "+styleDim.Render(status))
	border := strings.Repeat("─", 33)
	out = append(out, styleDim.Render("┌"+border+"┐"))
	for r := range 16 {
		row := m.matrixFrame[r]
		var sb strings.Builder
		sb.WriteString(styleDim.Render("│ "))
		for c := range 16 {
			if (row>>c)&1 != 0 {
				sb.WriteString(styleLedOn.Render("● "))
			} else {
				sb.WriteString(styleLedOff.Render("· "))
			}
		}
		sb.WriteString(styleDim.Render("│"))
		out = append(out, sb.String())
	}
	out = append(out, styleDim.Render("└"+border+"┘"))
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (m tuiModel) codeLines(maxLines int) []string {
	vis := maxLines - 1
	if vis < 1 {
		vis = 1
	}
	out := []string{
		fmt.Sprintf("CS:IP=%04X:%04X  (> 当前  * 断点)", m.regs.CS, m.regs.IP),
	}
	insts := disasm.Disassemble(m.codeMem, m.regs.CS, m.regs.IP, vis)
	for _, inst := range insts {
		cur := inst.Seg == m.regs.CS && inst.IP == m.regs.IP
		isBP := m.hasBP && inst.Seg == m.bpSeg && inst.IP == m.bpOff
		m1, m2 := " ", " "
		if cur {
			m1 = ">"
		}
		if isBP {
			m2 = "*"
		}
		bs := inst.Bytes
		if len(bs) > 6 {
			bs = bs[:6]
		}
		hexStr := strings.ToUpper(fmt.Sprintf("% X", bs))
		for len(hexStr) < 17 {
			hexStr += " "
		}
		line := m1 + m2 + fmt.Sprintf(" %04X:%04X %s %s", inst.Seg, inst.IP, hexStr, inst.Text)
		switch {
		case cur:
			out = append(out, stylePC.Render(">")+styleCurLine.Render(line[1:]))
		case isBP:
			out = append(out, " "+styleChanged.Render("*")+line[2:])
		default:
			out = append(out, line)
		}
	}
	return out
}

func (m tuiModel) memLines(maxLines, maxW int) []string {
	rows := maxLines - 2
	if rows < 1 {
		rows = 1
	}
	spaced := maxW >= 79
	var hdr strings.Builder
	if spaced {
		hdr.WriteString("           ")
		for c := range 16 {
			if c == 8 {
				hdr.WriteByte(' ')
			}
			hdr.WriteString(fmt.Sprintf("%02X", c))
			if c < 15 {
				hdr.WriteByte(' ')
			}
		}
	} else {
		hdr.WriteString("ADDR        ")
	}
	header := hdr.String()
	out := []string{
		fmt.Sprintf("MEM %04X:%04X  (Up/Dn/PgUp/PgDn 滚动, G 跳转, E 改字节)", m.memSeg, m.memOff),
		styleDim.Render(header),
	}
	for r := range rows {
		var hexPart strings.Builder
		ascii := make([]byte, 0, 16)
		for c := range 16 {
			idx := r*16 + c
			b := byte(0)
			if idx < len(m.mem) {
				b = m.mem[idx]
			}
			ch := byte('.')
			if b >= 32 && b < 127 {
				ch = b
			}
			ascii = append(ascii, ch)
			if spaced {
				if c == 8 {
					hexPart.WriteByte(' ')
				}
				hexPart.WriteString(fmt.Sprintf("%02X", b))
				if c < 15 {
					hexPart.WriteByte(' ')
				}
			} else {
				hexPart.WriteString(fmt.Sprintf("%02X", b))
			}
		}
		seg := m.memSeg
		off := uint16(int(m.memOff) + r*16)
		var line string
		if spaced {
			line = fmt.Sprintf("%04X:%04X  %s  |%s|", seg, off, hexPart.String(), string(ascii))
		} else {
			line = fmt.Sprintf("%04X:%04X %s %s", seg, off, hexPart.String(), string(ascii))
		}
		out = append(out, line)
	}
	return out
}

func (m tuiModel) consoleLines(maxLines int) []string {
	text := strings.ReplaceAll(string(m.console), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := make([]string, 0, 32)
	for ln := range strings.SplitSeq(text, "\n") {
		lines = append(lines, sanitizeConsoleLine(ln))
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	maxScroll := len(lines) - maxLines
	if maxScroll < 0 {
		maxScroll = 0
	}
	scroll := m.conScroll
	if scroll > maxScroll {
		scroll = maxScroll
	}
	end := len(lines) - scroll
	if end < 0 {
		end = 0
	}
	start := end - maxLines
	if start < 0 {
		start = 0
	}
	out := make([]string, 0, maxLines+1)
	out = append(out, lines[start:end]...)
	if len(out) == 0 {
		out = append(out, styleDim.Render("(串口输出将显示在这里: INT 21h/AH=02h)"))
	}
	if m.consoleIn {
		out = append(out, stylePC.Render("输入> ")+m.consoleInBuf+"_")
	}
	return out
}

func sanitizeConsoleLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s)
}

func (m tuiModel) ghostSuffix() string {
	if (m.inMode != inputLoad && m.inMode != inputMidi) || len(m.cands) == 0 {
		return ""
	}
	cand := m.cands[m.candIdx].Display
	if m.inBuf == "" {
		return cand
	}
	if strings.HasPrefix(strings.ToLower(cand), strings.ToLower(m.inBuf)) {
		return cand[len(m.inBuf):]
	}
	return " -> " + cand
}

func (m tuiModel) renderFooter() string {
	maxW := m.width
	if maxW < 20 {
		maxW = 20
	}
	if m.inMode != inputNone {
		prefix := " " + m.msg + " "
		typed := m.inBuf
		ghost := m.ghostSuffix()
		hint := "  (Enter 确认, Esc 取消)"
		if m.inMode == inputLoad || m.inMode == inputMidi {
			if len(m.cands) > 1 {
				hint = fmt.Sprintf("  (Tab 补全, Up/Dn %d/%d, Enter 确认, Esc 取消)", m.candIdx+1, len(m.cands))
			} else if len(m.cands) == 1 {
				hint = "  (Tab 补全, Enter 确认, Esc 取消)"
			}
		}
		used := lipgloss.Width(prefix) + lipgloss.Width(typed) + lipgloss.Width(ghost) + lipgloss.Width(hint)
		out := styleInput.Render(prefix+typed) + styleGhost.Render(ghost)
		if used <= maxW {
			out += styleInputHint.Render(hint)
			if pad := maxW - used; pad > 0 {
				out += styleInput.Render(strings.Repeat(" ", pad))
			}
			return out
		}
		plainBudget := maxW - lipgloss.Width(prefix) - lipgloss.Width(typed)
		if plainBudget < 0 {
			plainBudget = 0
		}
		ghost = clipLine(ghost, plainBudget)
		gap := maxW - lipgloss.Width(prefix) - lipgloss.Width(typed) - lipgloss.Width(ghost)
		if gap < 0 {
			gap = 0
		}
		return styleInput.Render(prefix+typed) + styleGhost.Render(ghost) + styleInput.Render(strings.Repeat(" ", gap))
	}

	leftText := " " + m.msg
	leftStyled := styleFooter.Render(leftText)
	if strings.Contains(m.msg, "失败") || strings.Contains(m.msg, "错误") {
		leftStyled = styleErr.Render(leftText)
	}
	hintText := "1/2/3/4/5 页签 | S 单步 R 运行 X 停止 B 断点 L 装载 Q 退出 "
	if m.tab == tabConsole && m.running {
		if m.consoleIn {
			hintText = "控制台输入中: Enter 发送, Esc 退出输入, Ctrl+C 停止 "
		} else {
			hintText = "运行中: Enter/I 控制台输入, X 停止, 1-5 页签 "
		}
	} else if m.tab == tabPiano && m.running {
		if m.pianoActive {
			hintText = "弹奏中: \\ 切布局 | [/] 八度 | -/= 音效 | / 播MIDI | Space 消音 | Esc 退出 "
		} else {
			hintText = "按 Enter 进入弹奏, O 播MIDI, X 停止, 1-5 页签 "
		}
	}
	leftW := lipgloss.Width(leftText)
	hintW := lipgloss.Width(hintText)
	if leftW+hintW > maxW {
		hintText = "Q 退出 "
		hintW = lipgloss.Width(hintText)
	}
	if leftW+hintW > maxW {
		leftText = clipLine(leftText, maxW-hintW-1)
		leftW = lipgloss.Width(leftText)
		leftStyled = styleFooter.Render(leftText)
	}
	gap := maxW - leftW - hintW
	if gap < 0 {
		gap = 0
	}
	return leftStyled + styleFooter.Render(strings.Repeat(" ", gap)) + styleFooterDim.Render(hintText)
}

func (m tuiModel) View() string {
	innerH := m.bodyInnerH()
	body := lipgloss.JoinHorizontal(lipgloss.Top, m.renderLeftPanel(innerH), " ", m.renderRightPanel(innerH))
	return m.renderTopBar() + "\n" + m.renderToolbar() + "\n" + body + "\n" + m.renderFooter()
}

func runTUI(dev Device) error {
	p := tea.NewProgram(newTUIModel(dev), tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err := p.Run()
	return err
}
