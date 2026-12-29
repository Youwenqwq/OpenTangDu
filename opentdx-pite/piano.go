package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	layoutDAW = iota
	layoutJianpu
	layoutVirtualPiano
	layoutCount
)

// Layout 0: DAW standard 2-octave chromatic layout (FL Studio / Ableton style).
var dawKeyOffsets = map[string]int{
	// Lower octave: C..B
	"z": 0, "s": 1, "x": 2, "d": 3, "c": 4, "v": 5,
	"g": 6, "b": 7, "h": 8, "n": 9, "j": 10, "m": 11,
	// Upper octave: C..E (+12..+28)
	"q": 12, "2": 13, "w": 14, "3": 15, "e": 16, "r": 17,
	"5": 18, "t": 19, "6": 20, "y": 21, "7": 22, "u": 23,
	"i": 24, "9": 25, "o": 26, "0": 27, "p": 28,
}

// Layout 1: 3x7 Jianpu / Genshin Lyre layout (3 full diatonic octaves, Shift = # sharp).
// Low (base-12): Z X C V B N M | Mid (base): A S D F G H J | High (base+12): Q W E R T Y U
var jianpuKeyOffsets = map[string]int{
	"z": -12, "x": -10, "c": -8, "v": -7, "b": -5, "n": -3, "m": -1,
	"a": 0, "s": 2, "d": 4, "f": 5, "g": 7, "h": 9, "j": 11,
	"q": 12, "w": 14, "e": 16, "r": 17, "t": 19, "y": 21, "u": 23,
}

// Layout 2: VirtualPiano 36-white-key continuous layout (1..0, q..p, a..l, z..m; Shift = # sharp).
// Maps 36 consecutive white keys starting at C2 (base-24) .. C7.
var vpWhiteKeys = "1234567890qwertyuiopasdfghjklzxcvbnm"
var vpShiftMap = map[string]string{
	"!": "1", "@": "2", "#": "3", "$": "4", "%": "5",
	"^": "6", "&": "7", "*": "8", "(": "9", ")": "0",
}
var majorScaleOffsets = [7]int{0, 2, 4, 5, 7, 9, 11}

var noteNames = [12]string{"C", "C#", "D", "D#", "E", "F", "F#", "G", "G#", "A", "A#", "B"}

func formatMidiNote(n int) string {
	if n < 0 {
		return "--"
	}
	return fmt.Sprintf("%s%d", noteNames[n%12], n/12-1)
}

func pianoLayoutLabel(layout int) string {
	switch layout {
	case layoutJianpu:
		return "简谱 3x7 (三八度)"
	case layoutVirtualPiano:
		return "VirtualPiano (全键盘)"
	default:
		return "DAW 双八度"
	}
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

func lookupPianoNote(layout, pianoOct int, rawKey string) (int, bool) {
	base := (pianoOct + 1) * 12 // e.g. pianoOct=4 => C4 = MIDI 60
	switch layout {
	case layoutDAW:
		off, ok := dawKeyOffsets[strings.ToLower(rawKey)]
		if !ok {
			return 0, false
		}
		return base + off, true

	case layoutJianpu:
		sharp := 0
		low := strings.ToLower(rawKey)
		if rawKey != low {
			sharp = 1
		}
		off, ok := jianpuKeyOffsets[low]
		if !ok {
			return 0, false
		}
		return base + off + sharp, true

	case layoutVirtualPiano:
		sharp := 0
		key := rawKey
		if mapped, ok := vpShiftMap[rawKey]; ok {
			key = mapped
			sharp = 1
		} else {
			low := strings.ToLower(rawKey)
			if rawKey != low {
				sharp = 1
			}
			key = low
		}
		idx := strings.Index(vpWhiteKeys, key)
		if idx < 0 || len(key) != 1 {
			return 0, false
		}
		octDelta := idx / 7
		deg := idx % 7
		// VirtualPiano starts 2 octaves below pianoOct (default C2..C7)
		vpBase := base - 24
		if vpBase < 36 {
			vpBase = 36
		}
		return vpBase + octDelta*12 + majorScaleOffsets[deg] + sharp, true
	}
	return 0, false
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

	raw := msg.String()
	k := strings.ToLower(raw)
	switch k {
	case "ctrl+c":
		return m.triggerAction("stop")
	case "esc":
		m.pianoActive = false
		m.midiPlaying = false
		m.pianoNote = -1
		m.msg = "已退出演奏模式并通知实验箱返回主菜单 (Enter 重新进入, 1-5 切换页签)。"
		dev := m.dev
		return m, func() tea.Msg {
			err := dev.WriteConsole([]byte{'~'})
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
	case `\`:
		m.pianoLayout = (m.pianoLayout + 1) % layoutCount
		m.msg = "切换键盘布局: " + pianoLayoutLabel(m.pianoLayout)
		return m, nil
	case "[":
		if m.pianoOct > 2 {
			m.pianoOct--
		}
		m.msg = fmt.Sprintf("八度下移: 基准 C%d", m.pianoOct)
		return m, nil
	case "]":
		if m.pianoOct < 5 {
			m.pianoOct++
		}
		m.msg = fmt.Sprintf("八度上移: 基准 C%d", m.pianoOct)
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

	if midiNote, ok := lookupPianoNote(m.pianoLayout, m.pianoOct, raw); ok {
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
	stateTxt := "未运行 (装载 MB86R6 按 B 或装载 SYNTH)"
	if m.running {
		if m.pianoActive {
			stateTxt = "弹奏就绪"
		} else {
			stateTxt = "待命 (按 Enter 开始弹奏)"
		}
	}

	out := []string{
		styleSection.Render("PC 键盘 / MIDI 实时演奏") + "  " + styleDim.Render(stateTxt),
		fmt.Sprintf("音符: %s  布局: %s  基准: C%d  音效: %s  %s",
			stylePC.Render(fmt.Sprintf("%-3s", formatMidiNote(m.pianoNote))),
			styleChanged.Render(pianoLayoutLabel(m.pianoLayout)),
			m.pianoOct, pianoFXLabel(m.pianoFX), autoTxt),
		"",
	}

	base := (m.pianoOct + 1) * 12
	renderCell := func(label string, midiNote int, black bool) string {
		cell := fmt.Sprintf(" %-2s", label)
		if m.pianoNote == midiNote {
			return styleKeyActive.Render(cell)
		}
		if black {
			return styleKeyBlack.Render(cell)
		}
		return styleKeyWhite.Render(cell)
	}

	switch m.pianoLayout {
	case layoutDAW:
		out = append(out, styleDim.Render(fmt.Sprintf("高音区 (C%d..E%d):", m.pianoOct+1, m.pianoOct+2)))
		out = append(out, "  "+
			renderCell("2", base+13, true)+" "+renderCell("3", base+15, true)+"     "+
			renderCell("5", base+18, true)+" "+renderCell("6", base+20, true)+" "+renderCell("7", base+22, true)+"     "+
			renderCell("9", base+25, true)+" "+renderCell("0", base+27, true))
		out = append(out,
			renderCell("Q", base+12, false)+" "+renderCell("W", base+14, false)+" "+renderCell("E", base+16, false)+" "+
				renderCell("R", base+17, false)+" "+renderCell("T", base+19, false)+" "+renderCell("Y", base+21, false)+" "+
				renderCell("U", base+23, false)+" "+renderCell("I", base+24, false)+" "+renderCell("O", base+26, false)+" "+
				renderCell("P", base+28, false))
		out = append(out, "")
		out = append(out, styleDim.Render(fmt.Sprintf("低音区 (C%d..B%d):", m.pianoOct, m.pianoOct)))
		out = append(out, "  "+
			renderCell("S", base+1, true)+" "+renderCell("D", base+3, true)+"     "+
			renderCell("G", base+6, true)+" "+renderCell("H", base+8, true)+" "+renderCell("J", base+10, true))
		out = append(out,
			renderCell("Z", base+0, false)+" "+renderCell("X", base+2, false)+" "+renderCell("C", base+4, false)+" "+
				renderCell("V", base+5, false)+" "+renderCell("B", base+7, false)+" "+renderCell("N", base+9, false)+" "+
				renderCell("M", base+11, false))

	case layoutJianpu:
		rows := []struct {
			title string
			keys  []string
			offs  []int
		}{
			{fmt.Sprintf("高音 C%d (1 2 3 4 5 6 7):", m.pianoOct+1), []string{"Q", "W", "E", "R", "T", "Y", "U"}, []int{12, 14, 16, 17, 19, 21, 23}},
			{fmt.Sprintf("中音 C%d (1 2 3 4 5 6 7):", m.pianoOct), []string{"A", "S", "D", "F", "G", "H", "J"}, []int{0, 2, 4, 5, 7, 9, 11}},
			{fmt.Sprintf("低音 C%d (1 2 3 4 5 6 7):", m.pianoOct-1), []string{"Z", "X", "C", "V", "B", "N", "M"}, []int{-12, -10, -8, -7, -5, -3, -1}},
		}
		for _, r := range rows {
			var parts []string
			for i, k := range r.keys {
				parts = append(parts, renderCell(k, base+r.offs[i], false))
			}
			out = append(out, styleDim.Render(r.title)+"  "+strings.Join(parts, " "))
			out = append(out, "")
		}
		out = append(out, styleDim.Render("提示: 按住 Shift + 字母 可弹对应升半音 (#)"))

	case layoutVirtualPiano:
		vpBase := base - 24
		if vpBase < 36 {
			vpBase = 36
		}
		rowDefs := []struct {
			label string
			start int
			end   int
		}{
			{"1..0:", 0, 10},
			{"Q..P:", 10, 20},
			{"A..L:", 20, 29},
			{"Z..M:", 29, 36},
		}
		for _, rd := range rowDefs {
			var parts []string
			for i := rd.start; i < rd.end; i++ {
				ch := strings.ToUpper(vpWhiteKeys[i : i+1])
				n := vpBase + (i/7)*12 + majorScaleOffsets[i%7]
				parts = append(parts, renderCell(ch, n, false))
			}
			out = append(out, styleDim.Render(fmt.Sprintf("%-6s", rd.label))+strings.Join(parts, " "))
		}
		out = append(out, "")
		out = append(out, styleDim.Render("提示: 兼容 VirtualPiano 36 白键琴谱，按住 Shift 弹黑键 (#)"))
	}

	out = append(out, "")
	if m.midiPlaying && m.midiTimeline != nil {
		el := time.Since(m.midiStart)
		if el > m.midiTimeline.Duration {
			el = m.midiTimeline.Duration
		}
		out = append(out, styleChanged.Render("MIDI 直播中: ")+filepath.Base(m.midiTimeline.Path)+
			fmt.Sprintf("  %s / %s  (Space 停止)", formatElapsed(el), formatElapsed(m.midiTimeline.Duration)))
	} else {
		out = append(out, styleDim.Render(`快捷键: \ 切换键盘布局 | [/] 八度 | -/= FC音效 | Tab 自动松手/延音 | Space 消音`))
		out = append(out, styleDim.Render("MIDI 直播: 按 / 选文件，或直接将 .mid 文件拖入窗口零编译实时播放"))
	}
	return out
}
