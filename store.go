package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	doneFile    = "done.txt"
	timeFmt     = "2006-01-02 15:04"
	maxFileSize = 10 << 20 // 10 MiB (list files)
	// done.txt only grows: startup warns above doneWarnSize and refuses to
	// start above maxFileSize. --archive still accepts files up to
	// maxArchiveSize so an oversized log can be trimmed.
	doneWarnSize   = 1 << 20   // 1 MiB
	maxArchiveSize = 100 << 20 // 100 MiB
	maxLineLen     = 4096
)

// list is one priority list backed by a text file (one task per line).
type list struct {
	name, file, icon, prio string
	accent, accentBg       string // ANSI styles
	items                  []string
	sel                    int
}

// readData reads a data file; a missing file is empty, any other error is
// returned so an unreadable file is never mistaken for an empty list.
func readData(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func (l *list) load() error {
	l.items = nil
	data, err := readData(l.file)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if line = sanitize(line); line != "" {
			l.items = append(l.items, line)
		}
	}
	l.sel = 0
	return nil
}

func (l *list) save() error {
	s := strings.Join(l.items, "\n")
	if s != "" {
		s += "\n"
	}
	return writeAtomic(l.file, []byte(s))
}

// selected returns the selected task, or false if the list is empty.
func (l *list) selected() (string, bool) {
	if len(l.items) == 0 {
		return "", false
	}
	return l.items[l.sel], true
}

// removeSel deletes the selected task and keeps the selection in range.
func (l *list) removeSel() {
	l.items = slices.Delete(l.items, l.sel, l.sel+1)
	l.sel = min(l.sel, max(len(l.items)-1, 0))
}

// insertAt puts task back at index i and selects it (undoing removeSel).
func (l *list) insertAt(i int, task string) {
	l.items = slices.Insert(l.items, i, task)
	l.sel = i
}

// moveSel swaps the selected task with its neighbour (d = -1 up, +1 down)
// and keeps the selection on it. It reports whether anything moved.
func (l *list) moveSel(d int) bool {
	j := l.sel + d
	if len(l.items) == 0 || j < 0 || j >= len(l.items) {
		return false
	}
	l.items[l.sel], l.items[j] = l.items[j], l.items[l.sel]
	l.sel = j
	return true
}

// sanitize drops control characters (incl. ESC) so task text can never
// inject terminal escape sequences.
func sanitize(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
}

// checkRegular refuses symlinks and non-regular files (missing is fine).
func checkRegular(path string) error {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file (symlink?)", path)
	}
	return nil
}

// writeAtomic writes to a private temp file and renames it over path, so a
// crash never leaves a truncated list and symlinks are never followed.
func writeAtomic(path string, data []byte) error {
	if err := checkRegular(path); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".dodo-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = tmp.Chmod(0o600)
	if err == nil {
		_, err = tmp.Write(data)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

// syncDir flushes a directory so a completed rename survives power loss.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	return err
}

// ---- done file: "YYYY-MM-DD HH:MM | max|min | task" ----

type doneEntry struct{ when, prio, text string }

func parseDone(line string) (doneEntry, error) {
	p := strings.SplitN(line, " | ", 3)
	if len(p) != 3 {
		return doneEntry{}, errors.New(`bad format, expected "YYYY-MM-DD HH:MM | max|min | task"`)
	}
	e := doneEntry{p[0], p[1], p[2]}
	if _, err := time.Parse(timeFmt, e.when); err != nil {
		return e, fmt.Errorf("invalid date %q", e.when)
	}
	if e.prio != "max" && e.prio != "min" {
		return e, fmt.Errorf("invalid priority %q (want max or min)", e.prio)
	}
	if strings.TrimSpace(e.text) == "" {
		return e, errors.New("empty task text")
	}
	return e, nil
}

// readDone reads done.txt, newest first. Malformed lines are skipped
// (startup validation already rejects them).
func readDone(path string) ([]doneEntry, error) {
	var out []doneEntry
	data, err := readData(path)
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if e, err := parseDone(sanitize(line)); err == nil {
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(a, b doneEntry) int { return strings.Compare(b.when, a.when) })
	return out, nil
}

// appendDone records a finished task and returns the entry written, so callers
// can roll it back with removeDone. It must succeed before the task is removed.
func appendDone(path, prio, text string) (doneEntry, error) {
	e := doneEntry{time.Now().Format(timeFmt), prio, text}
	if err := checkRegular(path); err != nil {
		return e, err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return e, err
	}
	// If a previous crash left a partial last line, start a fresh line so the
	// new entry is not glued onto it.
	prefix := ""
	if fi, serr := f.Stat(); serr == nil && fi.Size() > 0 {
		last := make([]byte, 1)
		if _, rerr := f.ReadAt(last, fi.Size()-1); rerr == nil && last[0] != '\n' {
			prefix = "\n"
		}
	}
	_, err = fmt.Fprint(f, prefix+e.line()+"\n")
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return e, err
}

const lockFile = ".lock"

// lockDir takes an exclusive, non-blocking lock on lockFile in dir so two instances never edit the same data. The lock is held until
// the process exits (the kernel releases it even on a crash).
func lockDir(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, lockFile), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("dodo: another instance is already using this data directory")
		}
		return nil, err
	}
	return f, nil
}

// line is the entry as stored in done.txt (without newline).
func (e doneEntry) line() string { return e.when + " | " + e.prio + " | " + e.text }

// removeDone deletes one entry from done.txt, rewriting it atomically.
func removeDone(path string, e doneEntry) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	i := slices.IndexFunc(lines, func(l string) bool { return sanitize(l) == e.line() })
	if i < 0 {
		return errors.New("entry not found in " + filepath.Base(path))
	}
	lines = slices.Delete(lines, i, i+1)
	out := strings.Join(lines, "\n")
	if out != "" {
		out += "\n"
	}
	return writeAtomic(path, []byte(out))
}

// ---- startup validation ----

// validateFile checks readability and integrity of a data file (size up to
// limit bytes); isDone adds the done-file line format. A missing file is not
// an error. It returns one message per problem (at most 10 per file).
func validateFile(path string, isDone bool, limit int64) []string {
	fi, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return []string{path + ": cannot stat: " + err.Error()}
	}
	if fi.Size() > limit {
		msg := fmt.Sprintf("%s: file too large (%d bytes, max %d)", path, fi.Size(), limit)
		if isDone {
			msg += "; trim it with: dodo --archive N (moves the N oldest entries to done.backup.<N>)"
		}
		return []string{msg}
	}
	f, err := os.Open(path)
	if err != nil {
		return []string{path + ": not readable: " + err.Error()}
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return []string{path + ": read error: " + err.Error()}
	}

	var issues []string
	for i, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if len(issues) == 10 {
			return append(issues, path+": too many problems, stopping")
		}
		if msg := checkLine(line, isDone); msg != "" {
			issues = append(issues, fmt.Sprintf("%s:%d: %s", path, i+1, msg))
		}
	}
	return issues
}

// checkLine returns a description of what is wrong with a line, or "".
func checkLine(line string, isDone bool) string {
	switch {
	case !utf8.ValidString(line):
		return "invalid UTF-8"
	case strings.IndexFunc(line, unicode.IsControl) >= 0:
		return "contains control characters (corrupted or CRLF?)"
	case len(line) > maxLineLen:
		return fmt.Sprintf("line too long (%d bytes)", len(line))
	case isDone:
		if _, err := parseDone(line); err != nil {
			return err.Error()
		}
	}
	return ""
}

// ---- done-log archiving ----

const backupPrefix = "done.backup."

// doneWarning returns a startup warning when done.txt has grown large, or "".
func doneWarning(path string) string {
	fi, err := os.Stat(path)
	if err != nil || fi.Size() <= doneWarnSize {
		return ""
	}
	n := 0
	if data, err := readData(path); err == nil {
		n = strings.Count(string(data), "\n")
	}
	return fmt.Sprintf("done list is too big: purge/backup old data with: dodo --archive %d", max(n/2, 1))
}

// nextBackupNumber returns 1 + the highest N among done.backup.N files in dir
// (1 when there are none).
func nextBackupNumber(dir string) (int, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	last := 0
	for _, e := range ents {
		if rest, ok := strings.CutPrefix(e.Name(), backupPrefix); ok {
			if n, err := strconv.Atoi(rest); err == nil && n > last {
				last = n
			}
		}
	}
	return last + 1, nil
}

// archiveDone moves the n oldest entries of done.txt (in dir) to a new
// done.backup.N file, N being one more than the highest existing number. The
// backup is written first, so a failure in between can only duplicate entries.
// It returns how many entries were moved and the backup file name.
func archiveDone(dir string, n int) (int, string, error) {
	if n <= 0 {
		return 0, "", errors.New("number of entries must be positive")
	}
	path := filepath.Join(dir, doneFile)
	if err := checkRegular(path); err != nil {
		return 0, "", err
	}
	if issues := validateFile(path, true, maxArchiveSize); len(issues) > 0 {
		return 0, "", errors.New("refusing to archive, " + doneFile + " failed validation:\n  - " + strings.Join(issues, "\n  - "))
	}
	data, err := readData(path)
	if err != nil {
		return 0, "", err
	}
	var lines []string
	for _, l := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	n = min(n, len(lines))
	if n == 0 {
		return 0, "", errors.New(doneFile + " has no entries")
	}

	// Oldest n by timestamp (stable, so file order breaks ties); the rest
	// keep their file order. Identical lines are interchangeable, so a count
	// per line text is enough to tell which ones moved.
	old := slices.Clone(lines)
	slices.SortStableFunc(old, func(a, b string) int {
		return strings.Compare(a[:len(timeFmt)], b[:len(timeFmt)])
	})
	old = old[:n]
	moved := map[string]int{}
	for _, l := range old {
		moved[l]++
	}
	var keep []string
	for _, l := range lines {
		if moved[l] > 0 {
			moved[l]--
		} else {
			keep = append(keep, l)
		}
	}

	num, err := nextBackupNumber(dir)
	if err != nil {
		return 0, "", err
	}
	name := backupPrefix + strconv.Itoa(num)
	if err := writeAtomic(filepath.Join(dir, name), []byte(strings.Join(old, "\n")+"\n")); err != nil {
		return 0, "", err
	}
	rest := strings.Join(keep, "\n")
	if rest != "" {
		rest += "\n"
	}
	if err := writeAtomic(path, []byte(rest)); err != nil {
		return 0, "", fmt.Errorf("%w (entries were copied to %s but not removed from %s)", err, name, doneFile)
	}
	return n, name, nil
}
