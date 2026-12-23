package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSanitize(t *testing.T) {
	tests := map[string]string{
		"plain":            "plain",
		"  padded  ":       "padded",
		"a\x1b]0;pwn\x07b": "a]0;pwnb",
		"tab\there\r":      "tabhere",
		"ação ✓":           "ação ✓",
	}
	for in, want := range tests {
		if got := sanitize(in); got != want {
			t.Errorf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseDone(t *testing.T) {
	good, err := parseDone("2026-12-12 10:34 | max | clean | with pipe")
	if err != nil || good.prio != "max" || good.text != "clean | with pipe" {
		t.Fatalf("good line: %+v, %v", good, err)
	}
	bad := []string{
		"",
		"no separators",
		"2026-12-12 10:34 | max",
		"2026-13-40 99:99 | max | x",
		"2026-12-12 10:34 | urgent | x",
		"2026-12-12 10:34 | min |   ",
	}
	for _, l := range bad {
		if _, err := parseDone(l); err == nil {
			t.Errorf("parseDone(%q) accepted a bad line", l)
		}
	}
}

func TestCheckLine(t *testing.T) {
	tests := []struct {
		line   string
		isDone bool
		bad    bool
	}{
		{"fine task", false, false},
		{"bad\xffutf8", false, true},
		{"ctrl\x01char", false, true},
		{"crlf\r", false, true},
		{strings.Repeat("x", maxLineLen+1), false, true},
		{"2026-12-12 10:34 | max | ok", true, false},
		{"just text", true, true},
	}
	for _, tc := range tests {
		if got := checkLine(tc.line, tc.isDone) != ""; got != tc.bad {
			t.Errorf("checkLine(%q, %v) bad=%v, want %v", tc.line, tc.isDone, got, tc.bad)
		}
	}
}

func TestValidateFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if got := validateFile(filepath.Join(dir, "missing"), true, maxFileSize); got != nil {
		t.Errorf("missing file: %v", got)
	}
	if got := validateFile(write("ok.txt", "a\n\nb\n"), false, maxFileSize); len(got) != 0 {
		t.Errorf("valid list: %v", got)
	}
	got := validateFile(write("d.txt", "2026-12-12 10:34 | max | ok\nbroken\n"), true, maxFileSize)
	if len(got) != 1 || !strings.Contains(got[0], "d.txt:2:") {
		t.Errorf("done file issues: %v", got)
	}
	many := validateFile(write("m.txt", strings.Repeat("x\x01\n", 30)), false, maxFileSize)
	if len(many) != 11 { // 10 problems + the "too many" marker
		t.Errorf("issues not capped: %d", len(many))
	}
}

func TestCheckRegularRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "link")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skip("symlinks unsupported")
	}
	if checkRegular(link) == nil {
		t.Error("symlink accepted")
	}
	if checkRegular(target) != nil || checkRegular(filepath.Join(dir, "none")) != nil {
		t.Error("regular/missing file rejected")
	}
}

func TestListSaveLoad(t *testing.T) {
	l := &list{file: filepath.Join(t.TempDir(), "l.txt")}
	l.items = []string{"one", "two"}
	if err := l.save(); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(l.file)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}
	l2 := &list{file: l.file}
	l2.load()
	if !slices.Equal(l2.items, l.items) {
		t.Errorf("loaded %v, want %v", l2.items, l.items)
	}
}

func TestMoveSel(t *testing.T) {
	l := &list{items: []string{"a", "b", "c"}}
	if l.moveSel(-1) {
		t.Error("moved above the top")
	}
	if !l.moveSel(1) || !slices.Equal(l.items, []string{"b", "a", "c"}) || l.sel != 1 {
		t.Errorf("down: %v sel=%d", l.items, l.sel)
	}
	l.sel = 2
	if l.moveSel(1) {
		t.Error("moved below the bottom")
	}
	if (&list{}).moveSel(1) {
		t.Error("moved in empty list")
	}
}

func TestRemoveSel(t *testing.T) {
	l := &list{items: []string{"a", "b"}, sel: 1}
	l.removeSel()
	if !slices.Equal(l.items, []string{"a"}) || l.sel != 0 {
		t.Errorf("%v sel=%d", l.items, l.sel)
	}
	l.removeSel()
	if len(l.items) != 0 || l.sel != 0 {
		t.Errorf("%v sel=%d", l.items, l.sel)
	}
}

func TestAppendAndLoadDone(t *testing.T) {
	doneFile := filepath.Join(t.TempDir(), doneFile)
	if err := os.WriteFile(doneFile, []byte("2026-01-01 08:00 | min | old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := appendDone(doneFile, "max", "new"); err != nil {
		t.Fatal(err)
	}
	got, _ := readDone(doneFile)
	if len(got) != 2 || got[0].text != "new" || got[1].text != "old" {
		t.Errorf("not newest first: %+v", got)
	}
	if validateFile(doneFile, true, maxFileSize) != nil {
		t.Error("appendDone wrote a line that fails validation")
	}
}

func TestStep(t *testing.T) {
	if step(0, 3, -1) != 0 || step(2, 3, 1) != 2 || step(1, 3, 1) != 2 || step(0, 0, 1) != 0 {
		t.Error("step out of range")
	}
}

func TestRowRenderClipsAndPads(t *testing.T) {
	r := row{segs: []seg{{"", "> "}, {fg, "a long task text"}}}
	out := r.render(10, "")
	if plain := stripANSI(out); rlen(plain) != 10 {
		t.Errorf("width = %d, want 10 (%q)", rlen(plain), plain)
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			for i < len(s) && s[i] != 'm' {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func TestRemoveDone(t *testing.T) {
	doneFile := filepath.Join(t.TempDir(), doneFile)
	content := "2026-01-01 08:00 | min | a\n2026-01-02 08:00 | max | b\n"
	if err := os.WriteFile(doneFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeDone(doneFile, doneEntry{"2026-01-01 08:00", "min", "a"}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(doneFile)
	if string(got) != "2026-01-02 08:00 | max | b\n" {
		t.Errorf("got %q", got)
	}
	if removeDone(doneFile, doneEntry{"x", "max", "nope"}) == nil {
		t.Error("missing entry not reported")
	}
}

func TestDisplayWidth(t *testing.T) {
	cases := map[string]int{"abc": 3, "日本": 4, "😀": 2, "e\u0301": 1, "a日b": 4}
	for s, want := range cases {
		if got := rlen(s); got != want {
			t.Errorf("rlen(%q) = %d, want %d", s, got, want)
		}
	}
	if got := clip("日本語", 5); got != "日本" {
		t.Errorf("clip split a wide char: %q", got)
	}
}

func TestArchiveDone(t *testing.T) {
	dir := t.TempDir()
	content := "2026-03-01 08:00 | min | c\n2026-01-01 08:00 | max | a\n2026-02-01 08:00 | min | b\n"
	if err := os.WriteFile(filepath.Join(dir, doneFile), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	n, name, err := archiveDone(dir, 2)
	if err != nil || n != 2 || name != "done.backup.1" {
		t.Fatalf("n=%d name=%q err=%v", n, name, err)
	}
	rest, _ := os.ReadFile(filepath.Join(dir, doneFile))
	if string(rest) != "2026-03-01 08:00 | min | c\n" {
		t.Errorf("remaining = %q", rest)
	}
	bak, _ := os.ReadFile(filepath.Join(dir, name))
	if string(bak) != "2026-01-01 08:00 | max | a\n2026-02-01 08:00 | min | b\n" {
		t.Errorf("backup = %q", bak)
	}
	if validateFile(filepath.Join(dir, name), true, maxFileSize) != nil {
		t.Error("backup fails validation")
	}
	// Every run creates a new file; numbering follows the highest existing one.
	if err := os.WriteFile(filepath.Join(dir, "done.backup.7"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	n, name, err = archiveDone(dir, 99)
	if err != nil || n != 1 || name != "done.backup.8" {
		t.Fatalf("second run n=%d name=%q err=%v", n, name, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "done.backup.1")); strings.Count(string(b), "\n") != 2 {
		t.Errorf("earlier backup modified: %q", b)
	}
	if _, _, err := archiveDone(dir, 1); err == nil {
		t.Error("empty done.txt should be reported")
	}
}

func TestArchiveRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := archiveDone(dir, 0); err == nil {
		t.Error("n=0 accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, doneFile), []byte("garbage\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := archiveDone(dir, 1); err == nil {
		t.Error("invalid done.txt accepted")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, doneFile)); string(b) != "garbage\n" {
		t.Error("done.txt modified despite validation failure")
	}
}

func TestDoneWarning(t *testing.T) {
	p := filepath.Join(t.TempDir(), doneFile)
	if err := os.WriteFile(p, []byte("2026-01-01 08:00 | max | a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if doneWarning(p) != "" {
		t.Error("warning for small file")
	}
	big := strings.Repeat("2026-01-01 08:00 | max | "+strings.Repeat("x", 70)+"\n", 15000)
	if err := os.WriteFile(p, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := doneWarning(p); !strings.Contains(w, "--archive 7500") {
		t.Errorf("warning = %q", w)
	}
	// Above the warning size but below the limit it still validates.
	if validateFile(p, true, maxFileSize) != nil {
		t.Error("1-10 MiB done.txt rejected")
	}
	if err := os.WriteFile(p, []byte(strings.Repeat("2026-01-01 08:00 | max | "+strings.Repeat("x", 70)+"\n", 110000)), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := validateFile(p, true, maxFileSize); len(got) != 1 || !strings.Contains(got[0], "--archive") {
		t.Errorf("done.txt over 10 MiB: want a too-large error mentioning --archive, got %v", got)
	}
	if validateFile(p, true, maxArchiveSize) != nil {
		t.Error("archive should accept an oversized done.txt")
	}
}

func TestParseArgs(t *testing.T) {
	ok := []struct {
		args []string
		n    int
		dir  string
	}{{nil, 0, ""}, {[]string{"/d"}, 0, "/d"}, {[]string{"--archive", "5"}, 5, ""}, {[]string{"--archive", "5", "."}, 5, "."}}
	for _, c := range ok {
		n, dir, err := parseArgs(c.args)
		if err != nil || n != c.n || dir != c.dir {
			t.Errorf("%v -> %d %q %v", c.args, n, dir, err)
		}
	}
	for _, bad := range [][]string{{"--archive"}, {"--archive", "x"}, {"--archive", "0"}, {"--archive", "-3"}, {"a", "b"}, {"--nope"}} {
		if _, _, err := parseArgs(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}
