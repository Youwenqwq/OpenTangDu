package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"sort"
	"time"
)

// MidiEvent is a single monophonic playback event for the 8086 SYNTH.EXE receiver.
// Note >= 0 is a MIDI note number (36..95 = C2..B6); Note < 0 means silence.
type MidiEvent struct {
	At   time.Duration
	Note int
}

// MidiTimeline holds a parsed, monophonic note timeline ready to stream over serial.
type MidiTimeline struct {
	Path     string
	Events   []MidiEvent
	Duration time.Duration
}

type midiRawNote struct {
	startMs float64
	endMs   float64
	note    int
}

type midiTempo struct {
	tick int
	us   int
}

func readVLQ(b []byte, p *int) (int, error) {
	val := 0
	for range 4 {
		if *p >= len(b) {
			return 0, fmt.Errorf("truncated MIDI VLQ")
		}
		c := b[*p]
		*p++
		val = (val << 7) | int(c&0x7F)
		if c&0x80 == 0 {
			return val, nil
		}
	}
	return val, nil
}

// ParseMidiFile parses a Standard MIDI File (.mid) into a clean monophonic MidiTimeline.
func ParseMidiFile(path string) (*MidiTimeline, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 14 || string(data[:4]) != "MThd" {
		return nil, fmt.Errorf("not a valid MIDI file (missing MThd)")
	}
	hdrLen := int(binary.BigEndian.Uint32(data[4:8]))
	ntrks := int(binary.BigEndian.Uint16(data[10:12]))
	division := int(binary.BigEndian.Uint16(data[12:14]))
	if division <= 0 || division&0x8000 != 0 {
		return nil, fmt.Errorf("unsupported MIDI time division: %d", division)
	}

	pos := 8 + hdrLen
	var tempos []midiTempo
	type rawTkNote struct{ s, e, n int }
	var rawNotes []rawTkNote

	for range ntrks {
		if pos+8 > len(data) || string(data[pos:pos+4]) != "MTrk" {
			break
		}
		tlen := int(binary.BigEndian.Uint32(data[pos+4 : pos+8]))
		p := pos + 8
		end := p + tlen
		if end > len(data) {
			end = len(data)
		}
		tick := 0
		running := byte(0)
		active := map[uint16]int{}

		for p < end {
			delta, err := readVLQ(data, &p)
			if err != nil {
				break
			}
			tick += delta
			if p >= end {
				break
			}
			st := data[p]
			if st&0x80 != 0 {
				p++
				if st < 0xF0 {
					running = st
				}
			} else {
				st = running
			}
			switch {
			case st == 0xFF:
				if p >= end {
					p = end
					break
				}
				mt := data[p]
				p++
				ml, err := readVLQ(data, &p)
				if err != nil || p+ml > end {
					p = end
					break
				}
				if mt == 0x51 && ml == 3 {
					us := int(data[p])<<16 | int(data[p+1])<<8 | int(data[p+2])
					tempos = append(tempos, midiTempo{tick: tick, us: us})
				}
				p += ml
			case st == 0xF0 || st == 0xF7:
				sl, err := readVLQ(data, &p)
				if err != nil || p+sl > end {
					p = end
					break
				}
				p += sl
			default:
				cmd := st & 0xF0
				ch := st & 0x0F
				if cmd == 0xC0 || cmd == 0xD0 {
					p++
					continue
				}
				if p+2 > end {
					p = end
					break
				}
				d1, d2 := int(data[p]), int(data[p+1])
				p += 2
				if ch == 9 { // skip percussion channel
					continue
				}
				key := uint16(ch)<<8 | uint16(d1)
				if cmd == 0x90 && d2 > 0 {
					if s, ok := active[key]; ok && tick > s {
						rawNotes = append(rawNotes, rawTkNote{s: s, e: tick, n: d1})
					}
					active[key] = tick
				} else if cmd == 0x80 || (cmd == 0x90 && d2 == 0) {
					if s, ok := active[key]; ok {
						delete(active, key)
						if tick > s {
							rawNotes = append(rawNotes, rawTkNote{s: s, e: tick, n: d1})
						}
					}
				}
			}
		}
		pos = end
	}

	if len(rawNotes) == 0 {
		return nil, fmt.Errorf("MIDI file contains no playable notes")
	}

	sort.Slice(tempos, func(i, j int) bool { return tempos[i].tick < tempos[j].tick })
	if len(tempos) == 0 || tempos[0].tick > 0 {
		tempos = append([]midiTempo{{tick: 0, us: 500000}}, tempos...)
	}
	tickToMs := func(tk int) float64 {
		ms := 0.0
		curT := 0
		curUs := tempos[0].us
		for _, tp := range tempos[1:] {
			if tk <= tp.tick {
				break
			}
			ms += float64(tp.tick-curT) * float64(curUs) / (float64(division) * 1000.0)
			curT, curUs = tp.tick, tp.us
		}
		ms += float64(tk-curT) * float64(curUs) / (float64(division) * 1000.0)
		return ms
	}

	notes := make([]midiRawNote, 0, len(rawNotes))
	for _, rn := range rawNotes {
		s, e := tickToMs(rn.s), tickToMs(rn.e)
		if e > s {
			notes = append(notes, midiRawNote{startMs: s, endMs: e, note: rn.n})
		}
	}
	// Sort by start time; on simultaneous chords, prefer highest pitch (melody).
	sort.Slice(notes, func(i, j int) bool {
		if notes[i].startMs != notes[j].startMs {
			return notes[i].startMs < notes[j].startMs
		}
		return notes[i].note > notes[j].note
	})

	// Trim leading silence so playback starts immediately.
	t0 := notes[0].startMs
	var evts []MidiEvent
	var curEnd float64
	for i, n := range notes {
		s := n.startMs - t0
		e := n.endMs - t0
		if i > 0 && s < notes[i-1].startMs-t0+15 {
			// Skip lower chord notes starting at the same onset.
			continue
		}
		if i+1 < len(notes) {
			nextS := notes[i+1].startMs - t0
			if nextS > s && e > nextS {
				e = nextS
			}
		}
		// Fold out-of-range notes into C2..B6 (36..95).
		pitch := n.note
		for pitch < 36 {
			pitch += 12
		}
		for pitch > 95 {
			pitch -= 12
		}
		evts = append(evts, MidiEvent{
			At:   time.Duration(s * float64(time.Millisecond)),
			Note: pitch,
		})
		// Add brief 20ms articulation gap if note is long enough.
		offAt := e
		if offAt-s >= 55 {
			offAt -= 20
		}
		evts = append(evts, MidiEvent{
			At:   time.Duration(offAt * float64(time.Millisecond)),
			Note: -1,
		})
		if e > curEnd {
			curEnd = e
		}
	}

	sort.SliceStable(evts, func(i, j int) bool { return evts[i].At < evts[j].At })
	return &MidiTimeline{
		Path:     path,
		Events:   evts,
		Duration: time.Duration(curEnd * float64(time.Millisecond)),
	}, nil
}
