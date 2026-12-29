//go:build windows

package main

import (
	"bytes"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"opentdxpite/disasm"
	"opentdxpite/mz"
)

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}

func formatHexDump(seg, off uint16, data []byte) string {
	var b strings.Builder
	for row := 0; row < len(data); row += 16 {
		end := row + 16
		if end > len(data) {
			end = len(data)
		}
		chunk := data[row:end]
		var hexPart, asciiPart strings.Builder
		for i := range 16 {
			if i < len(chunk) {
				v := chunk[i]
				hexPart.WriteString(fmt.Sprintf("%02X ", v))
				if v >= 32 && v < 127 {
					asciiPart.WriteByte(v)
				} else {
					asciiPart.WriteByte('.')
				}
			} else {
				hexPart.WriteString("   ")
			}
			if i == 7 {
				hexPart.WriteByte(' ')
			}
		}
		curSeg, curOff := LinearToSegOff(LinearAddr(seg, off) + uint32(row))
		fmt.Fprintf(&b, "%04X:%04X  %s |%s|\n", curSeg, curOff, hexPart.String(), asciiPart.String())
	}
	return b.String()
}

// streamConsoleAndInput drains serial console output to stdout until stopWhen returns true,
// timeout elapses (when durationSec > 0), or Ctrl-C is pressed. Optionally forwards stdin to WriteConsole.
func streamConsoleAndInput(dev Device, durationSec int, consoleIn bool, extraStop func([]byte) bool) (string, error) {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)

	var timer <-chan time.Time
	if durationSec > 0 {
		t := time.NewTimer(time.Duration(durationSec) * time.Second)
		defer t.Stop()
		timer = t.C
	}

	var stdinCh chan []byte
	if consoleIn {
		stdinCh = make(chan []byte, 16)
		go func() {
			buf := make([]byte, 64)
			for {
				n, err := os.Stdin.Read(buf)
				if n > 0 {
					cp := append([]byte(nil), buf[:n]...)
					select {
					case stdinCh <- cp:
					default:
					}
				}
				if err != nil {
					close(stdinCh)
					return
				}
			}
		}()
	}

	var recent []byte
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-sigCh:
			return "ctrl-c", nil
		case <-timer:
			return "timeout", nil
		case chunk, ok := <-stdinCh:
			if !ok {
				stdinCh = nil
				continue
			}
			if err := dev.WriteConsole(chunk); err != nil {
				return "", err
			}
		case <-ticker.C:
			data, err := dev.ReadConsole(20 * time.Millisecond)
			if err != nil {
				return "", err
			}
			if len(data) > 0 {
				_, _ = os.Stdout.Write(data)
				recent = append(recent, data...)
				if len(recent) > 64 {
					recent = recent[len(recent)-64:]
				}
				if extraStop != nil && extraStop(recent) {
					return "monitor", nil
				}
			}
		}
	}
}

func main() {
	command := flag.String("command", "", "empty=TUI, or: ports, probe, regs, step, run, stop, bp, load, read-mem, write-mem, disasm, reset")
	portName := flag.String("port", "auto", "serial port (auto = auto-detect USB-serial)")
	countFlag := flag.Int("count", 0, "instruction count for step (default 1) or disasm (default 16)")
	duration := flag.Int("duration-seconds", 10, "max run seconds for run/bp (0 = unlimited, stop with Ctrl-C)")
	consoleFlag := flag.Bool("console", false, "forward stdin to the running program's console in run mode")
	addrFlag := flag.String("addr", "", "segment:offset address (hex SSSS:OOOO) for bp/read-mem/write-mem/disasm")
	lenFlag := flag.Int("len", 128, "byte count for read-mem")
	dataFlag := flag.String("data", "", "hex bytes to write for write-mem (e.g. \"B8 34 12\")")
	fileFlag := flag.String("file", "", "path to .exe or .bin for load")
	segFlag := flag.String("seg", fmt.Sprintf("%04X", DefaultLoadSeg), "hex base segment for loading .exe/.bin (default 0800)")
	verifyFlag := flag.Bool("verify", true, "read back and verify memory after load")
	runFlag := flag.Bool("run", false, "start running immediately after load")
	flag.Parse()

	cmd := strings.ToLower(strings.TrimSpace(*command))

	if cmd == "ports" {
		ports, err := ListSerialPorts()
		if err != nil {
			fatal(err)
		}
		if len(ports) == 0 {
			fmt.Println("no serial ports found")
			return
		}
		for i, p := range ports {
			tag := ""
			if i == 0 {
				tag = " (auto-selected)"
			}
			fmt.Printf("%s\t%s%s\n", p.Name, p.Device, tag)
		}
		return
	}

	resolvedPort := strings.TrimSpace(*portName)
	if resolvedPort == "" || strings.EqualFold(resolvedPort, "auto") {
		detected, _, err := DetectDefaultPort()
		if err != nil && detected == "" {
			fatal(err)
		}
		resolvedPort = detected
	}

	dev, err := OpenSerial(resolvedPort)
	if err != nil {
		fatal(err)
	}
	defer dev.Close()

	if cmd == "" || cmd == "tui" {
		if _, err := dev.Handshake(); err != nil {
			fatal(err)
		}
		if err := runTUI(dev); err != nil {
			fatal(err)
		}
		return
	}

	hello, err := dev.Handshake()
	if err != nil {
		fatal(err)
	}
	fmt.Printf("port: %s\nhandshake: %s\n", resolvedPort, hello)

	printRegs := func() Regs {
		r, err := dev.ReadRegs()
		if err != nil {
			fatal(err)
		}
		fmt.Println(r.FormatSummary())
		return r
	}

	switch cmd {
	case "probe":
		printRegs()

	case "regs":
		printRegs()

	case "step":
		n := *countFlag
		if n <= 0 {
			n = 1
		}
		for i := range n {
			cs, ip, err := dev.Step()
			if err != nil {
				fatal(err)
			}
			r, err := dev.ReadRegs()
			if err != nil {
				fatal(err)
			}
			r.CS, r.IP = cs, ip
			code, err := dev.ReadMem(r.CS, r.IP, 16)
			if err != nil {
				fatal(err)
			}
			inst := disasm.Decode(code, r.CS, r.IP)
			if n > 1 {
				fmt.Printf("[step %d/%d]\n", i+1, n)
			}
			fmt.Println(r.FormatSummary())
			fmt.Printf("next: %04X:%04X  %-16s %s\n",
				inst.Seg, inst.IP, strings.ToUpper(hex.EncodeToString(inst.Bytes)), inst.Text)
		}

	case "run":
		if err := dev.Run(); err != nil {
			fatal(err)
		}
		fmt.Println("running... (Ctrl-C to stop early)")
		reason, err := streamConsoleAndInput(dev, *duration, *consoleFlag, nil)
		if err != nil {
			fatal(err)
		}
		fmt.Printf("\nstop reason: %s\n", reason)
		if err := dev.Stop(); err != nil {
			fatal(err)
		}
		printRegs()

	case "stop":
		if err := dev.Stop(); err != nil {
			fatal(err)
		}
		printRegs()

	case "bp":
		if strings.TrimSpace(*addrFlag) == "" {
			fatal(fmt.Errorf("-addr SSSS:OOOO is required for bp"))
		}
		seg, off, err := ParseSegOff(*addrFlag, DefaultLoadSeg)
		if err != nil {
			fatal(err)
		}
		if err := dev.RunTo(seg, off); err != nil {
			fatal(err)
		}
		fmt.Printf("running to breakpoint %04X:%04X... (Ctrl-C to break)\n", seg, off)
		reason, err := streamConsoleAndInput(dev, *duration, *consoleFlag, func(recent []byte) bool {
			return bytes.Contains(recent, []byte("\r\n>")) || bytes.Contains(recent, []byte("\n>"))
		})
		if err != nil {
			fatal(err)
		}
		fmt.Printf("\nstop reason: %s\n", reason)
		if err := dev.Stop(); err != nil {
			fatal(err)
		}
		printRegs()

	case "load":
		if strings.TrimSpace(*fileFlag) == "" {
			fatal(fmt.Errorf("-file is required for load"))
		}
		baseSegStr := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(*segFlag)), "0x")
		baseSegVal, err := strconv.ParseUint(baseSegStr, 16, 16)
		if err != nil {
			fatal(fmt.Errorf("invalid -seg %q: %w", *segFlag, err))
		}
		img, err := mz.LoadFile(*fileFlag, uint16(baseSegVal))
		if err != nil {
			fatal(err)
		}
		fmt.Printf("image: format=%s base=%04X size=%d entry=%04X:%04X ss:sp=%04X:%04X relocs=%d\n",
			img.Format, img.BaseSeg, len(img.Data), img.EntryCS, img.EntryIP, img.InitSS, img.InitSP, img.RelocCount)
		if err := UploadBytes(dev, img.BaseSeg, 0, img.Data, *verifyFlag, nil); err != nil {
			fatal(err)
		}
		if err := dev.SetEntry(img.EntryCS, img.EntryIP); err != nil {
			fatal(err)
		}
		if img.Format == "MZ" && img.InitSP != 0 {
			if err := dev.SetStack(img.InitSS, img.InitSP); err != nil {
				fatal(err)
			}
		}
		fmt.Printf("uploaded %d bytes at %04X:0000 (verify=%v), entry=%04X:%04X, ss:sp=%04X:%04X\n",
			len(img.Data), img.BaseSeg, *verifyFlag, img.EntryCS, img.EntryIP, img.InitSS, img.InitSP)
		if *runFlag {
			if err := dev.Run(); err != nil {
				fatal(err)
			}
			fmt.Println("running... (Ctrl-C to stop early)")
			reason, err := streamConsoleAndInput(dev, *duration, *consoleFlag, nil)
			if err != nil {
				fatal(err)
			}
			fmt.Printf("\nstop reason: %s\n", reason)
			if err := dev.Stop(); err != nil {
				fatal(err)
			}
			printRegs()
		}

	case "read-mem":
		addrStr := strings.TrimSpace(*addrFlag)
		if addrStr == "" {
			addrStr = fmt.Sprintf("%04X:0000", DefaultLoadSeg)
		}
		seg, off, err := ParseSegOff(addrStr, DefaultLoadSeg)
		if err != nil {
			fatal(err)
		}
		if *lenFlag <= 0 || *lenFlag > 65536 {
			fatal(fmt.Errorf("-len must be in 1..65536"))
		}
		data, err := dev.ReadMem(seg, off, *lenFlag)
		if err != nil {
			fatal(err)
		}
		fmt.Print(formatHexDump(seg, off, data))

	case "write-mem":
		if strings.TrimSpace(*addrFlag) == "" || strings.TrimSpace(*dataFlag) == "" {
			fatal(fmt.Errorf("-addr and -data are required for write-mem"))
		}
		seg, off, err := ParseSegOff(*addrFlag, DefaultLoadSeg)
		if err != nil {
			fatal(err)
		}
		payload, err := parseHexBytes(*dataFlag)
		if err != nil {
			fatal(err)
		}
		if err := dev.WriteMem(seg, off, payload); err != nil {
			fatal(err)
		}
		back, err := dev.ReadMem(seg, off, len(payload))
		if err != nil {
			fatal(err)
		}
		if !bytes.Equal(back, payload) {
			fatal(fmt.Errorf("write-mem verify mismatch: got % X, want % X", back, payload))
		}
		fmt.Printf("wrote and verified %d bytes at %04X:%04X\n", len(payload), seg, off)

	case "disasm":
		addrStr := strings.TrimSpace(*addrFlag)
		if addrStr == "" {
			addrStr = fmt.Sprintf("%04X:0000", DefaultLoadSeg)
		}
		seg, off, err := ParseSegOff(addrStr, DefaultLoadSeg)
		if err != nil {
			fatal(err)
		}
		n := *countFlag
		if n <= 0 {
			n = 16
		}
		if n > 2000 {
			n = 2000
		}
		buf, err := dev.ReadMem(seg, off, n*12+32)
		if err != nil {
			fatal(err)
		}
		for _, inst := range disasm.Disassemble(buf, seg, off, n) {
			fmt.Printf("%04X:%04X  %-22s %s\n",
				inst.Seg, inst.IP, strings.ToUpper(hex.EncodeToString(inst.Bytes)), inst.Text)
		}

	case "reset":
		if err := dev.Reset(); err != nil {
			fatal(err)
		}
		fmt.Println("monitor soft reset complete")
		printRegs()

	default:
		fatal(fmt.Errorf("unknown command %q", cmd))
	}
}
