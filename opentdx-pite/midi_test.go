package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseMidiFileReal(t *testing.T) {
	// Smoke test against the workspace MIDI if present; otherwise build a synthetic SMF.
	midPath := "/home/youwenqwq/tasks/asm/最后一哈_主旋律.mid"
	if _, err := os.Stat(midPath); err != nil {
		// Minimal valid Type 0 SMF with one C4 quarter note.
		raw := []byte{
			'M', 'T', 'h', 'd', 0, 0, 0, 6, 0, 0, 0, 1, 0, 96,
			'M', 'T', 'r', 'k', 0, 0, 0, 12,
			0x00, 0x90, 60, 100,
			0x60, 0x80, 60, 0,
			0x00, 0xFF, 0x2F, 0x00,
		}
		midPath = filepath.Join(t.TempDir(), "test.mid")
		if err := os.WriteFile(midPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tl, err := ParseMidiFile(midPath)
	if err != nil {
		t.Fatalf("ParseMidiFile: %v", err)
	}
	if len(tl.Events) < 2 || tl.Duration <= 0 {
		t.Fatalf("unexpected timeline: events=%d dur=%v", len(tl.Events), tl.Duration)
	}
}

func TestTUIPianoKeySendsNoteByte(t *testing.T) {
	dev := newMockDevice("COM8")
	m := newTUIModel(dev)
	m.running = true
	m.tab = tabPiano
	m.pianoActive = true

	nextM, cmd := m.Update(keyRunes("z"))
	if cmd == nil {
		t.Fatal("expected send command for piano key z")
	}
	m2 := nextM.(tuiModel)
	if m2.pianoNote != 60 { // C4 = MIDI 60
		t.Fatalf("pianoNote = %d, want 60 (C4)", m2.pianoNote)
	}
	view := m2.View()
	if !strings.Contains(view, "PC 键盘 / MIDI 实时演奏") || !strings.Contains(view, "C4") {
		t.Fatalf("piano view missing expected header/note")
	}
}

func TestPianoMultipleLayouts(t *testing.T) {
	// Jianpu 3x7: 'a' = C4 (60), 'A' (Shift) = C#4 (61), 'q' = C5 (72), 'z' = C3 (48)
	if n, ok := lookupPianoNote(layoutJianpu, 4, "a"); !ok || n != 60 {
		t.Fatalf("jianpu 'a' = (%d,%v), want (60,true)", n, ok)
	}
	if n, ok := lookupPianoNote(layoutJianpu, 4, "A"); !ok || n != 61 {
		t.Fatalf("jianpu 'A' = (%d,%v), want (61,true)", n, ok)
	}
	if n, ok := lookupPianoNote(layoutJianpu, 4, "q"); !ok || n != 72 {
		t.Fatalf("jianpu 'q' = (%d,%v), want (72,true)", n, ok)
	}
	if n, ok := lookupPianoNote(layoutJianpu, 4, "z"); !ok || n != 48 {
		t.Fatalf("jianpu 'z' = (%d,%v), want (48,true)", n, ok)
	}
	// VirtualPiano: '1' = C2 (36), '!' = C#2 (37), '8' = C3 (48)
	if n, ok := lookupPianoNote(layoutVirtualPiano, 4, "1"); !ok || n != 36 {
		t.Fatalf("vp '1' = (%d,%v), want (36,true)", n, ok)
	}
	if n, ok := lookupPianoNote(layoutVirtualPiano, 4, "!"); !ok || n != 37 {
		t.Fatalf("vp '!' = (%d,%v), want (37,true)", n, ok)
	}
	if n, ok := lookupPianoNote(layoutVirtualPiano, 4, "8"); !ok || n != 48 {
		t.Fatalf("vp '8' = (%d,%v), want (48,true)", n, ok)
	}
}
