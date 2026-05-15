package vt

import (
	"sync"

	uv "github.com/charmbracelet/ultraviolet"
)

// DefaultScrollbackSize is the default maximum number of lines in the scrollback buffer.
const DefaultScrollbackSize = 10000

// Scrollback represents a scrollback buffer that stores lines scrolled off the screen.
//
// Each entry in lines has a parallel entry in wrappedToNext indicating whether
// the line was an autowrap continuation that flowed into the next line at
// scroll-off time. Reflow uses this metadata to join continuation chains into
// logical lines and re-chop them at a new width on screen resize. (initech
// ini-szir.)
type Scrollback struct {
	lines         []uv.Line
	wrappedToNext []bool
	maxLines      int
	linePool      sync.Pool
}

// NewScrollback creates a new scrollback buffer with the given maximum number of lines.
func NewScrollback(maxLines int) *Scrollback {
	if maxLines <= 0 {
		maxLines = DefaultScrollbackSize
	}
	cap0 := min(maxLines, 1000)
	return &Scrollback{
		lines:         make([]uv.Line, 0, cap0),
		wrappedToNext: make([]bool, 0, cap0),
		maxLines:      maxLines,
	}
}

// Push adds a line to the scrollback buffer with the given wrap-continuation
// flag. If wrappedToNext is true, the next pushed line is treated as a
// continuation of this line for the purposes of Reflow.
//
// If the buffer is full, the oldest line is removed (FIFO eviction).
func (s *Scrollback) Push(line uv.Line, wrappedToNext bool) {
	if s == nil || s.maxLines <= 0 {
		return
	}

	// Find last non-empty cell to trim trailing empty cells.
	// This helps with wrapping and window resizing.
	lastNonEmpty := -1
	for i := len(line) - 1; i >= 0; i-- {
		c := &line[i]
		if !c.IsZero() && !c.Equal(&uv.EmptyCell) {
			lastNonEmpty = i
			break
		}
	}

	trimmed := line[:lastNonEmpty+1]
	var recycled uv.Line
	if len(s.lines) >= s.maxLines {
		// Reuse the evicted line buffer when possible to avoid a fresh
		// allocation for every push once scrollback is full.
		recycled = s.lines[0]
		copy(s.lines, s.lines[1:])
		s.lines = s.lines[:len(s.lines)-1]
		copy(s.wrappedToNext, s.wrappedToNext[1:])
		s.wrappedToNext = s.wrappedToNext[:len(s.wrappedToNext)-1]
	}

	dst := s.acquireLine(len(trimmed), recycled)
	copy(dst, trimmed)
	s.lines = append(s.lines, dst)
	s.wrappedToNext = append(s.wrappedToNext, wrappedToNext)
}

// PushN adds n lines from the buffer starting at line y to the scrollback.
// wrappedToNext is a per-pushed-line slice indicating whether each line was
// an autowrap continuation source. Pass nil for "no wrap information" — every
// line is recorded as not-wrapped.
func (s *Scrollback) PushN(buf *uv.RenderBuffer, y, n int, wrappedToNext []bool) {
	if s == nil || buf == nil || n <= 0 {
		return
	}

	for i := range min(n, buf.Height()-y) {
		if line := buf.Line(y + i); line != nil {
			wrap := false
			if i < len(wrappedToNext) {
				wrap = wrappedToNext[i]
			}
			s.Push(line, wrap)
		}
	}
}

// Len returns the number of lines in the scrollback buffer.
func (s *Scrollback) Len() int {
	if s == nil {
		return 0
	}
	return len(s.lines)
}

// MaxLines returns the maximum number of lines the scrollback buffer can hold.
func (s *Scrollback) MaxLines() int {
	if s == nil {
		return 0
	}
	return s.maxLines
}

// SetMaxLines sets the maximum number of lines in the scrollback buffer.
// If the current number of lines exceeds the new maximum, oldest lines are removed.
func (s *Scrollback) SetMaxLines(maxLines int) {
	if s == nil || maxLines <= 0 {
		return
	}

	s.maxLines = maxLines
	if len(s.lines) > maxLines {
		trimmed := s.lines[:len(s.lines)-maxLines]
		for _, line := range trimmed {
			s.releaseLine(line)
		}
		s.lines = s.lines[len(s.lines)-maxLines:]
		s.wrappedToNext = s.wrappedToNext[len(s.wrappedToNext)-maxLines:]
	}
}

// Reflow re-wraps the scrollback to the given width by joining
// autowrap-continuation chains into logical lines and re-chopping each at
// newWidth. Called by Screen.Resize so historical content above the resize
// point reads at the new width instead of the visible seam initech ini-szir
// reported.
//
// Algorithm:
//  1. Walk lines + wrappedToNext, gathering each continuation chain into a
//     logical line.
//  2. Re-chop each logical line at newWidth into new physical lines.
//  3. CJK guard: if a chop boundary would split the start cell of a
//     double-width cluster, back off by 1 cell (the wide cell shifts to the
//     next physical row).
//  4. Replace lines + wrappedToNext slices.
//
// Existing entries with wrappedToNext=false (the default for content pushed
// before this metadata existed) are treated as standalone logical lines and
// stay at their original wrap. That matches the agreed migration behavior:
// pre-fix scrollback shows up at its original wrap until naturally evicted.
func (s *Scrollback) Reflow(newWidth int) {
	if s == nil || newWidth <= 0 || len(s.lines) == 0 {
		return
	}

	// Step 1: build logical lines by joining continuation chains.
	var logical []uv.Line
	var current uv.Line
	for i, line := range s.lines {
		current = append(current, line...)
		if i < len(s.wrappedToNext) && s.wrappedToNext[i] {
			continue
		}
		logical = append(logical, current)
		current = nil
	}
	if current != nil {
		logical = append(logical, current)
	}

	// Step 2 + 3: re-chop each logical line at newWidth, respecting
	// double-width cell boundaries.
	var newLines []uv.Line
	var newFlags []bool
	for _, lg := range logical {
		if len(lg) == 0 {
			newLines = append(newLines, uv.Line{})
			newFlags = append(newFlags, false)
			continue
		}
		i := 0
		for i < len(lg) {
			end := i + newWidth
			if end > len(lg) {
				end = len(lg)
			}
			// CJK guard: if the cell at end-1 is a double-width start, back
			// off so it isn't split. This pushes the wide cell into the next
			// physical row (which is correct — it can't be rendered split).
			if end < len(lg) && end-1 >= 0 && lg[end-1].Width == 2 {
				end--
			}
			if end <= i {
				// Defensive: avoid infinite loop on degenerate widths.
				end = i + 1
			}
			row := append(uv.Line(nil), lg[i:end]...)
			newLines = append(newLines, row)
			newFlags = append(newFlags, end < len(lg))
			i = end
		}
	}

	// Step 4: replace, respecting maxLines (oldest first if we somehow grew).
	if len(newLines) > s.maxLines {
		drop := len(newLines) - s.maxLines
		for _, line := range newLines[:drop] {
			s.releaseLine(line)
		}
		newLines = newLines[drop:]
		newFlags = newFlags[drop:]
	}
	for _, line := range s.lines {
		s.releaseLine(line)
	}
	s.lines = newLines
	s.wrappedToNext = newFlags
}

// Line returns the line at the given index.
// Index 0 is the oldest line, Len()-1 is the most recent.
// Returns nil if index is out of bounds.
func (s *Scrollback) Line(index int) uv.Line {
	if s == nil || index < 0 || index >= len(s.lines) {
		return nil
	}
	return s.lines[index]
}

// Lines returns all lines in the scrollback buffer.
// Index 0 is the oldest line.
func (s *Scrollback) Lines() []uv.Line {
	if s == nil {
		return nil
	}
	return s.lines
}

// Clear removes all lines from the scrollback buffer.
func (s *Scrollback) Clear() {
	if s == nil {
		return
	}
	for _, line := range s.lines {
		s.releaseLine(line)
	}
	s.lines = s.lines[:0]
	s.wrappedToNext = s.wrappedToNext[:0]
}

func (s *Scrollback) acquireLine(size int, recycled uv.Line) uv.Line {
	if cap(recycled) >= size {
		return recycled[:size]
	}
	if recycled != nil {
		s.releaseLine(recycled)
	}
	if v := s.linePool.Get(); v != nil {
		pooled := v.(uv.Line)
		if cap(pooled) >= size {
			return pooled[:size]
		}
		s.releaseLine(pooled)
	}
	return make(uv.Line, size)
}

func (s *Scrollback) releaseLine(line uv.Line) {
	if cap(line) == 0 {
		return
	}
	s.linePool.Put(line[:0])
}

// CellAt returns the cell at the given position in the scrollback buffer.
// x is the column, y is the line index (0 = oldest).
// Returns nil if position is out of bounds.
func (s *Scrollback) CellAt(x, y int) *uv.Cell {
	line := s.Line(y)
	if line == nil || x < 0 || x >= len(line) {
		return nil
	}
	return &line[x]
}
