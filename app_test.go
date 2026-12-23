package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeScreen feeds scripted keys and prompt answers to the app.
type fakeScreen struct {
	rows, cols int
	keys       []string
	answers    []string // prompt results; "\x1b" means cancelled
	prompts    []string // initial values seen by prompt
}

func (f *fakeScreen) enter() func()    { return func() {} }
func (f *fakeScreen) size() (int, int) { return f.rows, f.cols }
func (f *fakeScreen) readKey() string {
	if len(f.keys) == 0 {
		return "ctrl-c"
	}
	k := f.keys[0]
	f.keys = f.keys[1:]
	return k
}
func (f *fakeScreen) prompt(_, initial string) (string, bool) {
	f.prompts = append(f.prompts, initial)
	a := f.answers[0]
	f.answers = f.answers[1:]
	return a, a != "\x1b"
}

// newTestApp creates an app in a fresh temp dir with the given list contents.
func newTestApp(t *testing.T, maxItems, minItems string) (*app, *fakeScreen) {
	t.Helper()
	a := newApp()
	if err := a.setDir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	for i, content := range []string{maxItems, minItems} {
		if err := os.WriteFile(a.lists[i].file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		a.lists[i].load()
	}
	f := &fakeScreen{rows: 20, cols: 60}
	a.term = f
	a.out = &bytes.Buffer{}
	return a, f
}

func press(a *app, keys ...string) {
	for _, k := range keys {
		if a.viewDone {
			a.doneKey(k)
		} else {
			a.listKey(k)
		}
	}
}

func fileLines(t *testing.T, name string) []string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(strings.ReplaceAll(string(data), "\n", " "))
}

func TestNavigationAndSwitch(t *testing.T) {
	a, _ := newTestApp(t, "a\nb\nc\n", "x\n")
	press(a, "down", "j", "j", "up")
	if a.lists[0].sel != 1 {
		t.Errorf("sel = %d, want 1", a.lists[0].sel)
	}
	press(a, "tab")
	if a.cur != 1 {
		t.Error("tab did not switch list")
	}
	press(a, "left")
	if a.cur != 0 {
		t.Error("left did not switch back")
	}
}

func TestAddEditDelete(t *testing.T) {
	a, f := newTestApp(t, "a\n", "")
	f.answers = []string{"b", "B!", "\x1b"}
	press(a, "a")
	if !slices.Equal(a.lists[0].items, []string{"a", "b"}) || a.lists[0].sel != 1 {
		t.Fatalf("add: %v sel=%d", a.lists[0].items, a.lists[0].sel)
	}
	press(a, "e")
	if f.prompts[len(f.prompts)-1] != "b" {
		t.Errorf("edit prompt not pre-filled: %q", f.prompts)
	}
	if !slices.Equal(fileLines(t, a.lists[0].file), []string{"a", "B!"}) {
		t.Errorf("edit not saved: %v", fileLines(t, a.lists[0].file))
	}
	press(a, "e") // cancelled with Esc
	if a.lists[0].items[1] != "B!" {
		t.Error("cancelled edit changed the task")
	}
	press(a, "d")
	if !slices.Equal(fileLines(t, a.lists[0].file), []string{"a"}) {
		t.Errorf("delete: %v", fileLines(t, a.lists[0].file))
	}
}

func TestReorderKeys(t *testing.T) {
	a, _ := newTestApp(t, "a\nb\nc\n", "")
	press(a, "J", "shift-down", "K")
	if got := a.lists[0].items; !slices.Equal(got, []string{"b", "a", "c"}) {
		t.Errorf("order = %v", got)
	}
	press(a, "shift-up")
	if !slices.Equal(fileLines(t, a.lists[0].file), []string{"a", "b", "c"}) {
		t.Errorf("saved order = %v", fileLines(t, a.lists[0].file))
	}
}

func TestMoveBetweenLists(t *testing.T) {
	a, _ := newTestApp(t, "a\nb\n", "")
	press(a, "m")
	if !slices.Equal(fileLines(t, a.lists[0].file), []string{"b"}) || !slices.Equal(fileLines(t, a.lists[1].file), []string{"a"}) {
		t.Errorf("max=%v min=%v", fileLines(t, a.lists[0].file), fileLines(t, a.lists[1].file))
	}
}

func TestDoneAndUndo(t *testing.T) {
	a, _ := newTestApp(t, "a\n", "b\n")
	press(a, "x", "tab", "x")
	if len(a.lists[0].items)+len(a.lists[1].items) != 0 {
		t.Fatal("tasks not removed")
	}
	press(a, "v")
	if !a.viewDone || len(a.done) != 2 {
		t.Fatalf("viewDone=%v done=%v", a.viewDone, a.done)
	}
	prio := a.done[0].prio
	press(a, "u")
	if len(a.done) != 1 {
		t.Errorf("undo left %d done entries", len(a.done))
	}
	back := a.lists[0]
	if prio == "min" {
		back = a.lists[1]
	}
	if len(back.items) != 1 {
		t.Errorf("task not restored to %s list", prio)
	}
	press(a, "esc")
	if a.viewDone {
		t.Error("esc did not leave the done view")
	}
	press(a, "v", "u", "u") // empty view: undo is a no-op
	if len(a.done) != 0 {
		t.Errorf("done entries left: %v", a.done)
	}
}

// ---- screen rendering through a tiny terminal emulator ----

// emulate renders output (cursor moves, clear, SGR ignored) to plain lines.
func emulate(out string, rows, cols int) []string {
	grid := make([][]rune, rows)
	for i := range grid {
		grid[i] = []rune(strings.Repeat(" ", cols))
	}
	r, c := 0, 0
	rs := []rune(out)
	for i := 0; i < len(rs); i++ {
		switch ch := rs[i]; ch {
		case 0x1b:
			j := i + 2
			for j < len(rs) && (rs[j] < 0x40 || rs[j] > 0x7e) {
				j++
			}
			if j >= len(rs) {
				break
			}
			params := string(rs[i+2 : j])
			switch rs[j] {
			case 'H':
				r, c = 0, 0
				if rr, cc, ok := strings.Cut(params, ";"); ok {
					r, c = atoi(rr)-1, atoi(cc)-1
				}
			case 'J':
				for k := range grid {
					grid[k] = []rune(strings.Repeat(" ", cols))
				}
			}
			i = j
		case '\r':
			c = 0
		case '\n':
			r++
		default:
			if r >= 0 && r < rows && c >= 0 && c < cols {
				grid[r][c] = ch
			}
			c++
		}
	}
	lines := make([]string, rows)
	for i, g := range grid {
		lines[i] = strings.TrimRight(string(g), " ")
	}
	return lines
}

func atoi(s string) int {
	n := 0
	for _, ch := range s {
		n = n*10 + int(ch-'0')
	}
	return n
}

func render(a *app, f *fakeScreen) []string {
	a.out.(*bytes.Buffer).Reset()
	a.draw()
	return emulate(a.out.(*bytes.Buffer).String(), f.rows, f.cols)
}

func TestDrawFitsTerminal(t *testing.T) {
	for _, size := range [][2]int{{10, 40}, {24, 80}, {12, 30}} {
		a, f := newTestApp(t, "first task\nsecond\n", "low one\n")
		f.rows, f.cols = size[0], size[1]
		lines := render(a, f)
		for i, l := range lines {
			if rlen(l) > f.cols {
				t.Errorf("%v line %d too wide: %q", size, i, l)
			}
		}
		text := strings.Join(lines, "\n")
		for _, want := range []string{"DoDo", "HIGH · 2", "LOW · 1", "first task", "low one", "q quit"} {
			if !strings.Contains(text, want) {
				t.Errorf("%v: missing %q in\n%s", size, want, text)
			}
		}
		if lines[f.rows-2] == "" {
			t.Errorf("%v: footer row empty", size)
		}
	}
}

func TestFooterNarrowKeepsQuit(t *testing.T) {
	hints := []hintItem{{"a", "add", 1}, {"x", "done", 2}, {"q", "quit", 0}}
	if got := stripANSI(footer(hints, 80)); strings.Contains(got, "…") || !strings.Contains(got, "q quit") {
		t.Errorf("wide: %q", got)
	}
	narrow := stripANSI(footer(hints, 18))
	if !strings.Contains(narrow, "q quit") || !strings.Contains(narrow, "…") || strings.Contains(narrow, "x done") {
		t.Errorf("narrow: %q", narrow)
	}
	if rlen(narrow) > 18 {
		t.Errorf("footer wider than terminal: %q", narrow)
	}
}

func TestDoneViewDraws(t *testing.T) {
	a, f := newTestApp(t, "", "")
	if err := os.WriteFile(a.donePath, []byte("2026-01-01 08:00 | max | old\n2026-02-01 08:00 | min | new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	press(a, "v")
	text := strings.Join(render(a, f), "\n")
	if !strings.Contains(text, "DONE · 2") || strings.Index(text, "new") > strings.Index(text, "old") {
		t.Errorf("done view:\n%s", text)
	}
	if !strings.Contains(text, "u undo") {
		t.Errorf("no undo hint:\n%s", text)
	}
}

// ---- key parsing ----

func TestParseKey(t *testing.T) {
	tests := map[string]string{
		"a": "a", "J": "J", "é": "é", "\x1b[A": "up", "\x1b[B": "down", "\x1b[C": "right",
		"\x1b[D": "left", "\x1b[1;2A": "shift-up", "\x1b[1;2B": "shift-down",
		"\x1b[H": "home", "\x1bOH": "home", "\x1b[F": "end", "\x1b[3~": "delete",
		"\x1b[1~": "home", "\x1b[4~": "end", "\t": "tab", "\r": "enter", "\x7f": "backspace",
		"\x03": "ctrl-c", "\x15": "ctrl-u", "\x1b": "esc", "\x1b[99X": "", "\x1b[1;5C": "right",
	}
	for in, want := range tests {
		if got := parseKey(bufio.NewReader(strings.NewReader(in))); got != want {
			t.Errorf("parseKey(%q) = %q, want %q", in, got, want)
		}
	}
	// a sequence must be consumed whole: the next key is read cleanly
	r := bufio.NewReader(strings.NewReader("\x1b[1;2Ax"))
	if parseKey(r) != "shift-up" || parseKey(r) != "x" {
		t.Error("escape sequence not fully consumed")
	}
	if parseKey(bufio.NewReader(strings.NewReader(""))) != "ctrl-c" {
		t.Error("EOF should quit")
	}
}

func TestAbout(t *testing.T) {
	a, f := newTestApp(t, "", "")
	a.dir = "/some/data"
	f.rows = 30
	press(a, "?")
	text := strings.Join(render(a, f), "\n")
	for _, want := range []string{"About", "DoDo " + version, "/some/data", "GNU GPL v3", repoURL} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
}

// symlinkList replaces a list's file with a symlink so every save of it fails.
func symlinkList(t *testing.T, l *list) {
	t.Helper()
	target := l.file + ".target"
	if err := os.Rename(l.file, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, l.file); err != nil {
		t.Fatal(err)
	}
}

func TestMoveRollsBackWhenSourceSaveFails(t *testing.T) {
	a, _ := newTestApp(t, "a\nb\n", "")
	symlinkList(t, a.lists[0])
	press(a, "m")
	if !slices.Equal(a.lists[0].items, []string{"a", "b"}) || len(a.lists[1].items) != 0 {
		t.Errorf("memory: max=%v min=%v", a.lists[0].items, a.lists[1].items)
	}
	if got := fileLines(t, a.lists[1].file); len(got) != 0 {
		t.Errorf("destination not rolled back on disk: %v", got)
	}
	if !strings.HasPrefix(a.msg, "Error") {
		t.Errorf("msg = %q", a.msg)
	}
}

func TestMoveDestinationFailureChangesNothing(t *testing.T) {
	a, _ := newTestApp(t, "a\n", "")
	symlinkList(t, a.lists[1])
	press(a, "m")
	if !slices.Equal(a.lists[0].items, []string{"a"}) || len(a.lists[1].items) != 0 {
		t.Errorf("memory: max=%v min=%v", a.lists[0].items, a.lists[1].items)
	}
	if got := fileLines(t, a.lists[0].file); !slices.Equal(got, []string{"a"}) {
		t.Errorf("source file changed: %v", got)
	}
}

func TestDoneRollsBackWhenListSaveFails(t *testing.T) {
	a, _ := newTestApp(t, "a\nb\n", "")
	symlinkList(t, a.lists[0])
	press(a, "down", "x")
	if !slices.Equal(a.lists[0].items, []string{"a", "b"}) || a.lists[0].sel != 1 {
		t.Errorf("list = %v sel=%d", a.lists[0].items, a.lists[0].sel)
	}
	if got, _ := readDone(a.donePath); len(got) != 0 {
		t.Errorf("done entry not rolled back: %+v", got)
	}
}

func TestLoadReportsUnreadableFile(t *testing.T) {
	// A directory in place of the file makes ReadFile fail with a non-ENOENT error.
	l := &list{file: t.TempDir()}
	if l.load() == nil {
		t.Error("unreadable list file reported as empty")
	}
	if _, err := readDone(t.TempDir()); err == nil {
		t.Error("unreadable done file reported as empty")
	}
	missing := &list{file: filepath.Join(t.TempDir(), "none.txt")}
	if err := missing.load(); err != nil {
		t.Errorf("missing file should be an empty list: %v", err)
	}
}

func TestLockDirIsExclusive(t *testing.T) {
	dir := t.TempDir()
	first, err := lockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := lockDir(dir); err == nil {
		second.Close()
		t.Fatal("second lock on the same directory succeeded")
	}
	first.Close() // releases the lock
	again, err := lockDir(dir)
	if err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	again.Close()
}

func TestAppendDoneAfterPartialLine(t *testing.T) {
	p := filepath.Join(t.TempDir(), doneFile)
	if err := os.WriteFile(p, []byte("2026-01-01 08:00 | mi"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := appendDone(p, "max", "new"); err != nil {
		t.Fatal(err)
	}
	got, _ := readDone(p)
	if len(got) != 1 || got[0].text != "new" {
		t.Errorf("new entry glued to partial line: %+v", got)
	}
}

func TestWriteAtomicReplacesAndKeepsMode(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f.txt")
	for _, c := range []string{"one\n", "two\n"} {
		if err := writeAtomic(p, []byte(c)); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(p); string(b) != "two\n" {
		t.Errorf("got %q", b)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", fi.Mode().Perm())
	}
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".dodo-*")); len(m) != 0 {
		t.Errorf("temp files left: %v", m)
	}
}

func BenchmarkDoneViewDraw(b *testing.B) {
	a := newApp()
	a.term, a.out = &fakeScreen{rows: 30, cols: 80}, &bytes.Buffer{}
	for i := 0; i < 100000; i++ {
		a.done = append(a.done, doneEntry{"2026-01-01 08:00", "max", "task"})
	}
	a.viewDone, a.doneSel = true, 99999
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.out.(*bytes.Buffer).Reset()
		a.draw()
	}
}

func TestDoneViewShowsLastEntryOfLargeLog(t *testing.T) {
	a, f := newTestApp(t, "", "")
	for i := 0; i < 5000; i++ {
		a.done = append(a.done, doneEntry{"2026-01-01 08:00", "max", fmt.Sprintf("task%d", i)})
	}
	a.viewDone, a.doneSel = true, 4999
	if text := strings.Join(render(a, f), "\n"); !strings.Contains(text, "task4999") {
		t.Errorf("selected last entry not visible:\n%s", text)
	}
}
