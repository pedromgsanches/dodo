package main

import (
	"bufio"
	"fmt"
	"os"
	"syscall"
	"unicode"
	"unsafe"
)

// terminal wraps the controlling terminal: raw mode, size and key input.
type terminal struct {
	in   *bufio.Reader
	orig *syscall.Termios // settings at startup, restored for line input and exit
}

func newTerminal() *terminal {
	t := &terminal{in: bufio.NewReader(os.Stdin)}
	if tio, err := getTermios(); err == nil {
		t.orig = tio
	}
	return t
}

// raw switches to raw mode with echo off (like cfmakeraw).
func (t *terminal) raw() {
	if t.orig == nil {
		return
	}
	r := *t.orig
	r.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP |
		syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	r.Oflag &^= syscall.OPOST
	r.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	r.Cflag &^= syscall.CSIZE | syscall.PARENB
	r.Cflag |= syscall.CS8
	r.Cc[syscall.VMIN], r.Cc[syscall.VTIME] = 1, 0
	_ = setTermios(&r)
}

// cooked restores the settings the terminal had at startup.
func (t *terminal) cooked() {
	if t.orig != nil {
		_ = setTermios(t.orig)
	}
}

// size returns the terminal size, defaulting to 24x80.
func (t *terminal) size() (rows, cols int) {
	var ws struct{ Row, Col, X, Y uint16 }
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, os.Stdin.Fd(), syscall.TIOCGWINSZ,
		uintptr(unsafe.Pointer(&ws)))
	if e != 0 || ws.Row == 0 || ws.Col == 0 {
		return 24, 80
	}
	return int(ws.Row), int(ws.Col)
}

func getTermios() (*syscall.Termios, error) {
	var tio syscall.Termios
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, os.Stdin.Fd(), ioctlGetTermios,
		uintptr(unsafe.Pointer(&tio)))
	if e != 0 {
		return nil, e
	}
	return &tio, nil
}

func setTermios(tio *syscall.Termios) error {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, os.Stdin.Fd(), ioctlSetTermios,
		uintptr(unsafe.Pointer(tio)))
	if e != 0 {
		return e
	}
	return nil
}

// screen is what the app needs from a terminal; tests provide a fake.
type screen interface {
	enter() (restore func())
	size() (rows, cols int)
	readKey() string
	// prompt edits a line; ok is false when the user cancelled with Esc.
	prompt(label, initial string) (text string, ok bool)
}

// enter switches to raw mode on the alternate screen; the returned
// function restores the terminal.
func (t *terminal) enter() (restore func()) {
	t.raw()
	fmt.Print("\x1b[?1049h\x1b[?25l")
	return func() {
		fmt.Print("\x1b[?25h\x1b[?1049l")
		t.cooked()
	}
}

func (t *terminal) readKey() string { return parseKey(t.in) }

// parseKey reads one key and returns its name: a single character (UTF-8
// aware), or one of "up", "down", "left", "right", "shift-up", "shift-down",
// "home", "end", "delete", "esc", "tab", "enter", "backspace", "ctrl-c",
// "ctrl-u". Unknown escape sequences yield "".
func parseKey(r *bufio.Reader) string {
	b, err := r.ReadByte()
	if err != nil {
		return "ctrl-c"
	}
	switch b {
	case 0x1b:
		return parseEscape(r)
	case 0x03:
		return "ctrl-c"
	case 0x09:
		return "tab"
	case 0x0a, 0x0d:
		return "enter"
	case 0x7f, 0x08:
		return "backspace"
	case 0x15:
		return "ctrl-u"
	case 0x01:
		return "home" // Ctrl+A
	case 0x05:
		return "end" // Ctrl+E
	}
	if b < 0x20 {
		return ""
	}
	_ = r.UnreadByte()
	c, _, err := r.ReadRune()
	if err != nil {
		return ""
	}
	return string(c)
}

func parseEscape(r *bufio.Reader) string {
	if r.Buffered() == 0 {
		return "esc"
	}
	b, _ := r.ReadByte()
	switch b {
	case 'O': // SS3, e.g. ESC O H
		c, _ := r.ReadByte()
		return csiName(string(c), "")
	case '[':
		var params []byte
		for {
			c, err := r.ReadByte()
			if err != nil {
				return ""
			}
			if c >= 0x40 && c <= 0x7e { // final byte
				return csiName(string(c), string(params))
			}
			params = append(params, c)
		}
	}
	return ""
}

func csiName(final, params string) string {
	shift := params == "1;2"
	switch final {
	case "A":
		if shift {
			return "shift-up"
		}
		return "up"
	case "B":
		if shift {
			return "shift-down"
		}
		return "down"
	case "C":
		return "right"
	case "D":
		return "left"
	case "H":
		return "home"
	case "F":
		return "end"
	case "~":
		switch params {
		case "1", "7":
			return "home"
		case "4", "8":
			return "end"
		case "3":
			return "delete"
		}
	}
	return ""
}

// prompt is a one-line editor on the bottom row. It stays in raw mode.
// Keys: characters, left/right, home/end, backspace, delete, Ctrl+U (clear
// to start), Enter to accept, Esc or Ctrl+C to cancel.
func (t *terminal) prompt(label, initial string) (string, bool) {
	text := []rune(sanitize(initial))
	pos := len(text)
	for {
		rows, cols := t.size()
		avail := max(cols-3-rlen(label), 1)
		// Scroll so the cursor stays visible, then fit as many cells as fit.
		start := 0
		for start < pos && rlen(string(text[start:pos])) > avail-1 {
			start++
		}
		end, w := start, 0
		for end < len(text) && w+runeWidth(text[end]) <= avail {
			w += runeWidth(text[end])
			end++
		}
		fmt.Printf("\x1b[%d;2H\x1b[2K\x1b[1m%s\x1b[0m%s\x1b[%d;%dH\x1b[?25h",
			rows, label, string(text[start:end]), rows, 2+rlen(label)+rlen(string(text[start:pos])))
		switch k := t.readKey(); k {
		case "enter":
			fmt.Print("\x1b[?25l")
			return sanitize(string(text)), true
		case "esc", "ctrl-c":
			fmt.Print("\x1b[?25l")
			return "", false
		case "left":
			pos = max(pos-1, 0)
		case "right":
			pos = min(pos+1, len(text))
		case "home":
			pos = 0
		case "end":
			pos = len(text)
		case "backspace":
			if pos > 0 {
				text = append(text[:pos-1], text[pos:]...)
				pos--
			}
		case "delete":
			if pos < len(text) {
				text = append(text[:pos], text[pos+1:]...)
			}
		case "ctrl-u":
			text, pos = text[pos:], 0
		default:
			if r := []rune(k); len(r) == 1 && !unicode.IsControl(r[0]) {
				text = append(text[:pos], append([]rune{r[0]}, text[pos:]...)...)
				pos++
			}
		}
	}
}
