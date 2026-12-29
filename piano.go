package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

var pianoKeyOffsets = map[string]int{
	// Lower octave: C..B
	"z": 0, "s": 1, "x": 2, "d": 3, "c": 4, "v": 5,
	"g": 6, "b": 7, "h": 8, "n": 9, "j": 10, "m": 11,
	// Upper octave: C..E (+12..+28)
	"q": 12, "2": 13, "w": 14, "3": 15, "e": 16, "r": 17,
	"5": 18, "t": 19, "6": 20, "y": 21, "7": 22, "u": 23,
	"i": 24, "9": 25, "o": 26, "0": 27, "p": 28,
}

var noteNames = [12]string{"C", "C#", "D", "D#", "E", "F", "F#", "G", "G#", "A", "A#", "B"}

func formatMidiNote(n int) string {
	if n < 0 {
		return "--"
	}
	return fmt.Sprintf("%s%d", noteNames[n%12], n/12-1)
}

func pianoFXLabel(fx int) string {
	switch fx {
	case 0:
		return "FC 颤音"
	case 1:
		return "FC 八度琶音"
	default:
		return "原声方波"
	}
}

func midiTickCmd() tea.Cmd {
	return tea.Tick(10*time.Millisecond, func(time.Time) tea.Msg {
		return tuiMidiTickMsg{}
	})
}

func pianoAutoOffCmd(seq uint64) tea.Cmd {
	return tea.Tick(280*time.Millisecond, func(time.Time) tea.Msg {
		return tuiPianoAutoOffMsg{seq: seq}
	})
}

func (m tuiModel) startMidiStream(path string) (tea.Model, tea.Cmd) {
	tl, err := ParseMidiFile(path)
	if err != nil {
		m.msg = "MIDI 解析失败: " + err.Error()
		return m, nil
	}
	m.midiTimeline = tl
	m.midiPlaying = true
	m.midiStart = time.Now()
	m.midiIdx = 0
	m.pianoNote = -1
	m.tab = tabPiano
	m.pianoActive = true
	m.msg = fmt.Sprintf("正在直播 MIDI: %s (%d 事件, %s)", filepath.Base(path), len(tl.Events), formatElapsed(tl.Duration))
	dev := m.dev
	fxByte := byte('0' + m.pianoFX)
	return m, tea.Batch(
		func() tea.Msg {
			err := dev.WriteConsole([]byte{'!', fxByte})
			return tuiConsoleSentMsg{n: 2, err: err}
		},
		midiTickCmd(),
	)
}

func (m tuiModel) handlePianoKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Support drag-and-drop .mid file even while in active piano mode.
	if msg.Paste || len(msg.Runes) > 3 {
		if dropped, ok := isExistingRegularFile(string(msg.Runes)); ok && strings.HasSuffix(strings.ToLower(dropped), ".mid") {
			return m.startMidiStream(dropped)
		}
	}

	k := strings.ToLower(msg.String())
	switch k {
	case "ctrl+c":
		return m.triggerAction("stop")
	case "esc":
		m.pianoActive = false
		m.midiPlaying = false
		m.pianoNote = -1
		m.msg = "已退出演奏模式 (Enter 重新进入, 1-5 切换页签)。"
		dev := m.dev
		return m, func() tea.Msg {
			err := dev.WriteConsole([]byte{' '})
			return tuiConsoleSentMsg{n: 1, err: err}
		}
	case " ":
		m.midiPlaying = false
		m.pianoNote = -1
		m.pianoSeq++
		dev := m.dev
		return m, func() tea.Msg {
			err := dev.WriteConsole([]byte{' '})
			return tuiConsoleSentMsg{n: 1, err: err}
		}
	case "[":
		if m.pianoOct > 2 {
			m.pianoOct--
		}
		m.msg = fmt.Sprintf("八度下移: C%d ~ E%d", m.pianoOct, m.pianoOct+2)
		return m, nil
	case "]":
		if m.pianoOct < 5 {
			m.pianoOct++
		}
		m.msg = fmt.Sprintf("八度上移: C%d ~ E%d", m.pianoOct, m.pianoOct+2)
		return m, nil
	case "-", "=":
		if k == "-" {
			m.pianoFX = (m.pianoFX + 2) % 3
		} else {
			m.pianoFX = (m.pianoFX + 1) % 3
		}
		m.msg = "切换音效: " + pianoFXLabel(m.pianoFX)
		dev := m.dev
		fxByte := byte('0' + m.pianoFX)
		return m, func() tea.Msg {
			err := dev.WriteConsole([]byte{fxByte})
			return tuiConsoleSentMsg{n: 1, err: err}
		}
	case "tab":
		m.pianoAutoOff = !m.pianoAutoOff
		if m.pianoAutoOff {
			m.msg = "松手模式: 自动停音 (280ms)"
		} else {
			m.msg = "松手模式: 延音保持 (Space 消音)"
		}
		return m, nil
	case "/", "ctrl+o":
		m.inMode = inputMidi
		m.inBuf = ""
		m.refreshCandidates()
		m.msg = "直播 MIDI 文件 (.mid):"
		return m, nil
	}

	if off, ok := pianoKeyOffsets[k]; ok {
		midiNote := (m.pianoOct+1)*12 + off
		if midiNote < 36 {
			midiNote = 36
		}
		if midiNote > 95 {
			midiNote = 95
		}
		m.midiPlaying = false
		m.pianoNote = midiNote
		m.pianoSeq++
		seq := m.pianoSeq
		cmdByte := byte(0x40 + (midiNote - 36))
		dev := m.dev
		sendCmd := func() tea.Msg {
			err := dev.WriteConsole([]byte{cmdByte})
			return tuiConsoleSentMsg{n: 1, err: err}
		}
		if m.pianoAutoOff {
			return m, tea.Batch(sendCmd, pianoAutoOffCmd(seq))
		}
		return m, sendCmd
	}
	return m, nil
}

func (m tuiModel) pianoLines(maxLines int) []string {
	autoTxt := "自动松手(280ms)"
	if !m.pianoAutoOff {
		autoTxt = "延音保持"
	}
	stateTxt := "未运行 (先装载 SYNTH.EXE 并按 R)"
	if m.running {
		if m.pianoActive {
			stateTxt = "弹奏就绪"
		} else {
			stateTxt = "待命 (按 Enter 开始弹奏)"
		}
	}

	out := []string{
		styleSection.Render("PC 键盘 / MIDI 实时演奏") + "  " + styleDim.Render(stateTxt),
		fmt.Sprintf("当前音符: %s   八度: C%d..E%d   音效: %s   %s",
			stylePC.Render(fmt.Sprintf("%-3s", formatMidiNote(m.pianoNote))),
			m.pianoOct, m.pianoOct+2, pianoFXLabel(m.pianoFX), autoTxt),
		"",
	}

	base := (m.pianoOct + 1) * 12
	renderKey := func(label string, off int, black bool) string {
		midiNote := base + off
		cell := fmt.Sprintf(" %-2s", label)
		if m.pianoNote == midiNote {
			return styleKeyActive.Render(cell)
		}
		if black {
			return styleKeyBlack.Render(cell)
		}
		return styleKeyWhite.Render(cell)
	}

	// Row 1: Upper octave (Q..P)
	out = append(out, styleDim.Render(fmt.Sprintf("高音区 (C%d..E%d):", m.pianoOct+1, m.pianoOct+2)))
	out = append(out, "  "+
		renderKey("2", 13, true)+" "+renderKey("3", 15, true)+"     "+
		renderKey("5", 18, true)+" "+renderKey("6", 20, true)+" "+renderKey("7", 22, true)+"     "+
		renderKey("9", 25, true)+" "+renderKey("0", 27, true))
	out = append(out,
		renderKey("Q", 12, false)+" "+renderKey("W", 14, false)+" "+renderKey("E", 16, false)+" "+
			renderKey("R", 17, false)+" "+renderKey("T", 19, false)+" "+renderKey("Y", 21, false)+" "+
			renderKey("U", 23, false)+" "+renderKey("I", 24, false)+" "+renderKey("O", 26, false)+" "+
			renderKey("P", 28, false))
	out = append(out, "")

	// Row 2: Lower octave (Z..M)
	out = append(out, styleDim.Render(fmt.Sprintf("低音区 (C%d..B%d):", m.pianoOct, m.pianoOct)))
	out = append(out, "  "+
		renderKey("S", 1, true)+" "+renderKey("D", 3, true)+"     "+
		renderKey("G", 6, true)+" "+renderKey("H", 8, true)+" "+renderKey("J", 10, true))
	out = append(out,
		renderKey("Z", 0, false)+" "+renderKey("X", 2, false)+" "+renderKey("C", 4, false)+" "+
			renderKey("V", 5, false)+" "+renderKey("B", 7, false)+" "+renderKey("N", 9, false)+" "+
			renderKey("M", 11, false))
	out = append(out, "")

	if m.midiPlaying && m.midiTimeline != nil {
		el := time.Since(m.midiStart)
		if el > m.midiTimeline.Duration {
			el = m.midiTimeline.Duration
		}
		out = append(out, styleChanged.Render("MIDI 直播中: ")+filepath.Base(m.midiTimeline.Path)+
			fmt.Sprintf("  %s / %s  (Space 停止)", formatElapsed(el), formatElapsed(m.midiTimeline.Duration)))
	} else {
		out = append(out, styleDim.Render("快捷键: [/] 切八度 | -/= 切FC音效 | Tab 切换自动松手/延音 | Space 消音"))
		out = append(out, styleDim.Render("MIDI 直播: 按 / 选文件，或直接将 .mid 文件拖入窗口零编译实时播放"))
	}
	return out
}
