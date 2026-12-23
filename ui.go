package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"
)

const (
	reset     = "\x1b[0m"
	bold      = "\x1b[1m"
	dim       = "\x1b[2m"
	grey      = "\x1b[38;5;240m"
	fg        = "\x1b[38;5;252m"
	doneColor = "\x1b[38;5;114m"
	msgColor  = "\x1b[38;5;221m"
)

// runeWidth is the number of terminal cells a rune occupies: 0 for combining
// marks and format characters (ZWJ, variation selectors), 2 for East Asian
// wide characters and emoji, 1 otherwise. It is an approximation of wcwidth
// built on the standard library only.
func runeWidth(r rune) int {
	switch {
	case r == 0 || unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		return 0
	case r >= 0x1100 && (r <= 0x115F || // Hangul Jamo
		r == 0x2329 || r == 0x232A ||
		(r >= 0x2E80 && r <= 0xA4CF && r != 0x303F) || // CJK, kana, Yi
		(r >= 0xAC00 && r <= 0xD7A3) || // Hangul syllables
		(r >= 0xF900 && r <= 0xFAFF) || // CJK compatibility
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF00 && r <= 0xFF60) || (r >= 0xFFE0 && r <= 0xFFE6) || // fullwidth
		(r >= 0x1F300 && r <= 0x1F64F) || // emoji
		(r >= 0x1F900 && r <= 0x1F9FF) ||
		(r >= 0x20000 && r <= 0x3FFFD)): // CJK extensions
		return 2
	}
	return 1
}

// rlen is the display width of s in terminal cells.
func rlen(s string) int {
	n := 0
	for _, r := range s {
		n += runeWidth(r)
	}
	return n
}

// clip cuts s to at most n cells, never splitting a wide character.
func clip(s string, n int) string {
	w := 0
	for i, r := range s {
		w += runeWidth(r)
		if w > n {
			return s[:i]
		}
	}
	return s
}

// seg is a run of text with one style; a row is a list of segs.
type seg struct{ style, text string }

type row struct {
	segs     []seg
	selected bool
}

// render fits the row into inner columns (clipping the last seg) and pads it.
// A selected row is drawn in selStyle with all other styles dropped.
func (r row) render(inner int, selStyle string) string {
	used := 0
	for _, s := range r.segs[:len(r.segs)-1] {
		used += rlen(s.text)
	}
	segs := slices.Clone(r.segs)
	last := &segs[len(segs)-1]
	last.text = clip(last.text, inner-used)
	used += rlen(last.text)

	var b strings.Builder
	if r.selected {
		b.WriteString(selStyle)
	}
	for _, s := range segs {
		if r.selected {
			b.WriteString(s.text)
		} else {
			b.WriteString(s.style + s.text + reset)
		}
	}
	b.WriteString(strings.Repeat(" ", max(inner-used, 0)))
	if r.selected {
		b.WriteString(reset)
	}
	return b.String()
}

// window returns the first visible index so that sel is inside a body of
// the given height.
func window(sel, body int) int { return max(sel-body+1, 0) }

// boxSpec describes a rounded box; draw renders it at column 2.
type boxSpec struct {
	title, border, titleStyle, selStyle string
	rows                                []row
	n                                   int           // with at: number of rows
	at                                  func(int) row // builds row i on demand (rows is ignored)
	sel                                 int
	empty                               string // shown when there are no rows
}

func (s boxSpec) draw(b *strings.Builder, h, w int) {
	inner := w - 2
	body := max(h-2, 1)

	b.WriteString(" " + s.border + "╭─" + s.titleStyle + s.title + reset + s.border +
		strings.Repeat("─", max(inner-1-rlen(s.title), 0)) + "╮" + reset + "\r\n")

	line := func(content string) {
		b.WriteString(" " + s.border + "│" + reset + content + s.border + "│" + reset + "\r\n")
	}
	n, at := len(s.rows), func(i int) row { return s.rows[i] }
	if s.at != nil {
		n, at = s.n, s.at
	}
	if n == 0 {
		n, at = 1, func(int) row { return row{segs: []seg{{grey, s.empty}}} }
	}
	start := window(s.sel, body)
	for i := 0; i < body; i++ {
		if k := start + i; k < n {
			line(at(k).render(inner, s.selStyle))
		} else {
			line(strings.Repeat(" ", inner))
		}
	}
	b.WriteString(" " + s.border + "╰" + strings.Repeat("─", inner) + "╯" + reset + "\r\n")
}

// hintItem is a footer key hint; a lower rank survives longer on narrow
// terminals.
type hintItem struct {
	key, desc string
	rank      int
}

func (h hintItem) width() int { return rlen(h.key) + 1 + rlen(h.desc) + 3 }

// footer joins the hints that fit in cols columns, keeping the original
// order and dropping the highest ranks first; "…" marks omitted hints.
func footer(hints []hintItem, cols int) string {
	budget := cols - 4
	order := make([]int, len(hints))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return hints[a].rank - hints[b].rank })
	keep := make([]bool, len(hints))
	used, omitted := 0, false
	for _, i := range order {
		if used+hints[i].width() > budget {
			omitted = true
			continue
		}
		used += hints[i].width()
		keep[i] = true
	}
	var b strings.Builder
	for i, h := range hints {
		if keep[i] {
			b.WriteString(bold + fg + h.key + reset + dim + " " + h.desc + reset + "   ")
		}
	}
	if omitted {
		b.WriteString(dim + "…" + reset)
	}
	return b.String()
}

// ---- screens ----

func (a *app) draw() {
	rows, cols := a.term.size()
	var b strings.Builder
	b.WriteString("\x1b[H\x1b[2J " + bold + fg + "DoDo" + reset + "\r\n")

	var keys string
	if a.viewAbout {
		a.aboutBox().draw(&b, rows-3, cols-2)
		keys = footer([]hintItem{{"any key", "back", 0}}, cols)
	} else if a.viewDone {
		a.doneBox().draw(&b, rows-3, cols-2)
		keys = footer([]hintItem{{"↑↓", "move", 1}, {"u", "undo", 2}, {"v/esc", "back", 3}, {"q", "quit", 0}}, cols)
	} else {
		h := (rows - 3) / 2
		for i, l := range a.lists {
			l.box(i == a.cur).draw(&b, h, cols-2)
		}
		keys = footer([]hintItem{
			{"↑↓", "move", 1}, {"a", "add", 2}, {"x", "done", 3}, {"e", "edit", 6},
			{"d", "delete", 5}, {"K/J", "reorder", 8}, {"v", "view done", 4},
			{"m", "swap", 7}, {"tab", "switch", 9}, {"?", "about", 10}, {"q", "quit", 0},
		}, cols)
	}
	fmt.Fprintf(&b, "\x1b[%d;2H%s", rows-1, keys)
	status := a.msg
	if status == "" {
		status = a.warn
	}
	fmt.Fprintf(&b, "\x1b[%d;2H%s%s%s", rows, msgColor, clip(status, cols-2), reset)
	_, _ = io.WriteString(a.out, b.String())
}

// box builds the drawing spec of a priority list; only the active one is coloured.
func (l *list) box(active bool) boxSpec {
	s := boxSpec{
		title:      fmt.Sprintf(" %s %s · %d ", l.icon, l.name, len(l.items)),
		border:     grey,
		titleStyle: dim,
		selStyle:   l.accentBg + bold,
		sel:        -1,
		empty:      "  nothing here — press a to add",
	}
	if active {
		s.border, s.titleStyle, s.sel = l.accent, bold+l.accent, l.sel
	}
	for i, t := range l.items {
		sel := active && i == l.sel
		prefix := "  "
		if sel {
			prefix = " ▌"
		}
		s.rows = append(s.rows, row{selected: sel, segs: []seg{
			{"", prefix}, {grey, fmt.Sprintf("%2d", i+1)}, {"", "  "}, {fg, t},
		}})
	}
	return s
}

func (a *app) doneBox() boxSpec {
	s := boxSpec{
		title:      fmt.Sprintf(" ✓ DONE · %d ", len(a.done)),
		border:     doneColor,
		titleStyle: bold,
		selStyle:   doneColor + "\x1b[7m" + bold,
		sel:        a.doneSel,
		empty:      "  nothing done yet — press x on a task",
	}
	s.n = len(a.done)
	// Only the visible rows are built, so a huge done log stays cheap to redraw.
	s.at = func(i int) row {
		e := a.done[i]
		prio := a.lists[0].accent
		if e.prio == a.lists[1].prio {
			prio = a.lists[1].accent
		}
		prefix := "   "
		if i == a.doneSel {
			prefix = " ▌ "
		}
		return row{selected: i == a.doneSel, segs: []seg{
			{"", prefix}, {grey, e.when}, {"", "  "}, {prio, e.prio}, {"", "  "}, {fg, e.text},
		}}
	}
	return s
}

// aboutBox describes the About screen.
func (a *app) aboutBox() boxSpec {
	line := func(label, text string) row {
		return row{segs: []seg{{"", "  "}, {grey, fmt.Sprintf("%-9s", label)}, {fg, text}}}
	}
	var rows []row
	for _, l := range strings.Split(strings.TrimRight(logo, "\n"), "\n") {
		rows = append(rows, row{segs: []seg{{doneColor, "  " + l}}})
	}
	rows = append(rows, row{segs: []seg{{"", ""}}})
	return boxSpec{
		title:      " ? About ",
		border:     doneColor,
		titleStyle: bold,
		sel:        -1,
		rows: append(rows, []row{
			{segs: []seg{{bold + fg, "  DoDo " + version}}},
			{segs: []seg{{dim, "  A minimalist terminal TODO manager"}}},
			{segs: []seg{{"", ""}}},
			line("Data", sanitize(a.dir)),
			line("Lists", "HIGH (high.txt), LOW (low.txt), DONE ("+doneFile+")"),
			{segs: []seg{{"", ""}}},
			line("License", "GNU GPL v3"),
			line("GitHub", repoURL),
		}...),
	}
}
