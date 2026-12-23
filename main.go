// DoDo - a minimalist terminal TODO manager.
//
// Two priority lists (high.txt, low.txt) plus a log of finished tasks
// (done.txt) live in $XDG_DATA_HOME/dodo (default ~/.local/share/dodo), or in
// the directory given as the first argument. `dodo --archive N` moves the N
// oldest done entries to done.backup.<N>.
//
// Keys: ↑/↓ j/k move | K/J Shift+↑/↓ reorder | Tab/←/→ switch list | a add | e edit | d delete
//
//	x done | m move to other priority | v done view | q quit
package main

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	version = "0.1.0"
	repoURL = "github.com/pedromgsanches/dodo"
)

//go:embed logo.txt
var logo string

type app struct {
	viewAbout bool
	dir       string // data directory in use (absolute)
	donePath  string // full path of done.txt
	term      screen
	out       io.Writer
	lists     [2]*list // 0 = max, 1 = min
	cur       int
	viewDone  bool
	done      []doneEntry
	doneSel   int
	msg       string
	warn      string   // persistent startup warning, shown while msg is empty
	lock      *os.File // held for the process lifetime
}

func newApp() *app {
	return &app{term: newTerminal(), out: os.Stdout, lists: [2]*list{
		{name: "HIGH", file: "high.txt", icon: "▲", prio: "max",
			accent: "\x1b[38;5;203m", accentBg: "\x1b[48;5;203m\x1b[38;5;16m"},
		{name: "LOW", file: "low.txt", icon: "▽", prio: "min",
			accent: "\x1b[38;5;75m", accentBg: "\x1b[48;5;75m\x1b[38;5;16m"},
	}}
}

const usage = `usage: dodo [dir]
       dodo --archive N [dir]   move the N oldest done entries to done.backup.<N>`

// parseArgs reads the command line: an optional data directory, or
// --archive N (N > 0) followed by an optional directory.
func parseArgs(args []string) (archive int, dir string, err error) {
	if len(args) > 0 && args[0] == "--archive" {
		if len(args) < 2 {
			return 0, "", errors.New("--archive needs a number")
		}
		if archive, err = strconv.Atoi(args[1]); err != nil || archive <= 0 {
			return 0, "", fmt.Errorf("--archive needs a positive number, got %q", args[1])
		}
		args = args[2:]
	}
	if len(args) > 1 {
		return 0, "", errors.New("too many arguments")
	}
	if len(args) == 1 {
		dir = args[0]
		if strings.HasPrefix(dir, "-") && dir != "-" {
			return 0, "", fmt.Errorf("unknown option %q", dir)
		}
	}
	return archive, dir, nil
}

// resolveDir returns the data directory: dir if given, else the default
// (created if missing).
func resolveDir(dir string) (string, error) {
	if dir != "" {
		return dir, nil
	}
	dir, err := dataDir()
	if err != nil {
		return "", err
	}
	return dir, os.MkdirAll(dir, 0o700)
}

// runArchive implements `dodo --archive N`.
func runArchive(dir string, n int) error {
	dir, err := resolveDir(dir)
	if err != nil {
		return err
	}
	a := newApp()
	if err := a.setDir(dir); err != nil {
		return err
	}
	lock, err := lockDir(a.dir) // also fails if dodo is running
	if err != nil {
		return err
	}
	defer lock.Close()
	moved, name, err := archiveDone(a.dir, n)
	if err != nil {
		return err
	}
	fmt.Printf("Moved %d oldest done entries to %s\n", moved, filepath.Join(a.dir, name))
	return nil
}

func main() {
	archive, dir, err := parseArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "dodo:", err)
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if archive > 0 {
		if err := runArchive(dir, archive); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	a := newApp()
	if err := a.startup(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	a.run()
}

// dataDir returns the default data directory: $XDG_DATA_HOME/dodo, or
// ~/.local/share/dodo when the variable is unset.
func dataDir() (string, error) {
	if x := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "dodo"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "dodo"), nil
}

// setDir makes dir (made absolute) the data directory and points every data
// file at it. The process working directory is never changed.
func (a *app) setDir(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(abs); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", abs)
	}
	a.dir = abs
	for _, l := range a.lists {
		l.file = filepath.Join(abs, filepath.Base(l.file))
	}
	a.donePath = filepath.Join(abs, doneFile)
	return nil
}

// startup sets the data directory, creates missing list files, validates
// every data file and loads the lists. It modifies nothing if validation fails.
func (a *app) startup(dir string) error {
	dir, err := resolveDir(dir)
	if err != nil {
		return err
	}
	if err := a.setDir(dir); err != nil {
		return err
	}
	lock, err := lockDir(a.dir)
	if err != nil {
		return err
	}
	a.lock = lock
	for _, l := range a.lists {
		if err := checkRegular(l.file); err != nil {
			return err
		}
		f, err := os.OpenFile(l.file, os.O_CREATE|os.O_RDONLY|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return err
		}
		f.Close()
	}

	var issues []string
	for _, l := range a.lists {
		issues = append(issues, validateFile(l.file, false, maxFileSize)...)
	}
	issues = append(issues, validateFile(a.donePath, true, maxFileSize)...)
	if len(issues) > 0 {
		return errors.New("dodo: data files failed validation, nothing was modified:\n  - " +
			strings.Join(issues, "\n  - ") + "\nFix or remove the offending lines and run again.")
	}

	for _, l := range a.lists {
		if err := l.load(); err != nil {
			return err
		}
	}
	a.warn = doneWarning(a.donePath)
	return nil
}

// step moves a selection by d inside [0, n-1].
func step(sel, n, d int) int { return max(0, min(sel+d, n-1)) }

// arrow maps up/down keys to -1/+1.
func arrow(k string) int {
	switch k {
	case "up", "k":
		return -1
	case "down", "j":
		return 1
	}
	return 0
}

// report sets the status line from the outcome of an action.
func (a *app) report(ok string, err error) {
	if err != nil {
		a.msg = "Error: " + err.Error()
	} else {
		a.msg = ok
	}
}

func (a *app) run() {
	defer a.term.enter()()
	for {
		a.draw()
		a.msg = ""
		k := a.term.readKey()
		if k == "ctrl-c" || (k == "q" && !a.viewDone) {
			return
		}
		if a.viewAbout {
			a.viewAbout = false // any key closes About
			continue
		}
		if a.viewDone {
			a.doneKey(k)
		} else {
			a.listKey(k)
		}
	}
}

func (a *app) doneKey(k string) {
	switch k {
	case "q", "v", "esc":
		a.viewDone = false
	case "u":
		a.undone()
	default:
		a.doneSel = step(a.doneSel, len(a.done), arrow(k))
	}
}

// undone sends the selected done entry back to its priority list. The task
// is saved in the list first, so a failure never loses it (worst case it
// appears in both places).
func (a *app) undone() {
	if len(a.done) == 0 {
		return
	}
	e := a.done[a.doneSel]
	idx := 0
	if e.prio == a.lists[1].prio {
		idx = 1
	}
	l := a.lists[idx]
	l.items = append(l.items, e.text)
	if err := l.save(); err != nil {
		l.items = l.items[:len(l.items)-1]
		a.report("", err)
		return
	}
	err := removeDone(a.donePath, e)
	if done, lerr := readDone(a.donePath); lerr != nil {
		err = errors.Join(err, lerr)
	} else {
		a.done = done
	}
	a.doneSel = step(a.doneSel, len(a.done), 0)
	a.report("Restored to "+l.name+".", err)
}

// rollbackErr annotates err with the outcome of its rollback, if that failed.
func rollbackErr(err, rerr error) error {
	if rerr != nil {
		return fmt.Errorf("%w (rollback failed: %v)", err, rerr)
	}
	return err
}

func (a *app) listKey(k string) {
	l := a.lists[a.cur]
	other := a.lists[1-a.cur]
	task, has := l.selected()

	switch k {
	case "up", "k", "down", "j":
		l.sel = step(l.sel, len(l.items), arrow(k))
	case "tab", "left", "right":
		a.cur = 1 - a.cur
	case "v":
		if done, err := readDone(a.donePath); err != nil {
			a.report("", err)
		} else {
			a.done, a.doneSel, a.viewDone = done, 0, true
		}
	case "?":
		a.viewAbout = true

	case "a":
		if t, ok := a.term.prompt("New task: ", ""); ok && t != "" {
			l.items = append(l.items, t)
			l.sel = len(l.items) - 1
			a.report("Added.", l.save())
		}
	case "e":
		if has {
			if t, ok := a.term.prompt("Edit: ", task); ok && t != "" {
				l.items[l.sel] = t
				a.report("Edited.", l.save())
			}
		}
	case "K", "J", "shift-up", "shift-down":
		d := -1
		if k == "J" || k == "shift-down" {
			d = 1
		}
		if l.moveSel(d) {
			a.report("Reordered.", l.save())
		}
	case "d":
		if has {
			l.removeSel()
			a.report("Deleted.", l.save())
		}
	case "x":
		if has {
			e, err := appendDone(a.donePath, l.prio, task)
			if err != nil {
				a.report("", err)
				return
			}
			sel := l.sel
			l.removeSel()
			if err := l.save(); err != nil {
				// Roll back so the task is not in both places.
				l.insertAt(sel, task)
				a.report("", rollbackErr(err, removeDone(a.donePath, e)))
				return
			}
			a.report("Done! ✓", nil)
		}
	case "m":
		if has {
			// Write the destination first: a failure between the two writes
			// can then only duplicate the task, never lose it.
			other.items = append(other.items, task)
			if err := other.save(); err != nil {
				other.items = other.items[:len(other.items)-1]
				a.report("", err)
				return
			}
			sel := l.sel
			l.removeSel()
			if err := l.save(); err != nil {
				l.insertAt(sel, task)
				other.items = other.items[:len(other.items)-1]
				a.report("", rollbackErr(err, other.save()))
				return
			}
			a.report("Moved to "+other.name+".", nil)
		}
	}
}
