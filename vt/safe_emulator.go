package vt

import (
	"image/color"
	"io"
	"strings"
	"sync"

	uv "github.com/charmbracelet/ultraviolet"
)

// SafeEmulator is a wrapper around an Emulator that adds concurrency safety.
type SafeEmulator struct {
	*Emulator
	mu sync.RWMutex
}

var _ Terminal = (*SafeEmulator)(nil)

// NewSafeEmulator creates a new SafeEmulator instance.
func NewSafeEmulator(w, h int) *SafeEmulator {
	return &SafeEmulator{
		Emulator: NewEmulator(w, h),
	}
}

// Write writes data to the emulator in a concurrency-safe manner.
func (se *SafeEmulator) Write(data []byte) (int, error) {
	se.mu.Lock()
	defer se.mu.Unlock()
	return se.Emulator.Write(data)
}

// Read reads data from the emulator's response pipe (DA/DSR/cursor-position
// reports written by an in-flight Write's ANSI dispatch). It deliberately
// does NOT take se.mu, unlike every other method here.
//
// Read's underlying e.pr.Read blocks until a response arrives, and that
// response can only be written from inside a concurrent Write call (which
// holds se.mu for its entire, possibly-blocking duration). If Read also took
// se.mu, Write could never be unblocked by a Read that can't acquire the
// lock Write is holding -- a permanent deadlock, hit by any TUI app that
// queries cursor position while output is also arriving (initech ini-xss5).
// Do not "fix" this by adding the lock.
//
// e.closed is an atomic.Bool specifically so Read stays race-free without
// one: safe to call concurrently with Write and Close. But Close does not
// wait for an in-flight Read to return before it runs -- the caller must
// ensure no goroutine is still calling Read when Close runs. Pane.Close's
// ordering (goWg.Wait for the Read-calling goroutine to exit, only then
// Close) is the reference pattern; RemotePane.Close sidesteps the question
// entirely by never calling Close.
func (se *SafeEmulator) Read(p []byte) (int, error) {
	return se.Emulator.Read(p)
}

// Resize resizes the emulator in a concurrency-safe manner.
func (se *SafeEmulator) Resize(w, h int) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.Resize(w, h)
}

// Render renders the emulator's current state in a concurrency-safe manner.
func (se *SafeEmulator) Render() string {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.Render()
}

// SetCell sets a cell in the emulator in a concurrency-safe manner.
func (se *SafeEmulator) SetCell(x, y int, cell *uv.Cell) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetCell(x, y, cell)
}

// CellAt retrieves a cell from the emulator in a concurrency-safe manner.
//
// CAUTION: the returned pointer aliases the live screen buffer. The lock is
// released the moment CellAt returns, so any read of the pointee (e.g.
// cell.Content) that happens after the call is UNSYNCHRONIZED against a
// concurrent Write, and can observe a torn value (initech ini-wizq). CellAt is
// safe ONLY when the caller holds a lock that also excludes Write — in this
// codebase that is p.renderMu, held by both Pane.Render and Pane.readLoop's
// call to Write. Everywhere else, use CellValueAt.
func (se *SafeEmulator) CellAt(x, y int) *uv.Cell {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.CellAt(x, y)
}

// CellValueAt returns a COPY of the cell at (x, y), safe for the caller to
// retain and read after the call returns without holding any lock. ok is
// false if the position is out of bounds (mirroring CellAt's nil return).
//
// This is the safe alternative to CellAt for any reader that does not already
// hold a lock excluding concurrent Write calls. uv.Cell is composed entirely
// of value types (string, int, and a color.Color interface over immutable
// concrete color values), so a copy taken under se.mu.RLock stays valid
// forever — including across a concurrent Write that mutates or relocates the
// live cell (initech ini-wizq).
func (se *SafeEmulator) CellValueAt(x, y int) (cell uv.Cell, ok bool) {
	se.mu.RLock()
	defer se.mu.RUnlock()
	c := se.Emulator.CellAt(x, y)
	if c == nil {
		return uv.Cell{}, false
	}
	return *c, true
}

// ScrollbackCellValueAt returns a COPY of the scrollback cell at (x, y). See
// CellValueAt: safe to read without holding any lock, unlike ScrollbackCellAt.
func (se *SafeEmulator) ScrollbackCellValueAt(x, y int) (cell uv.Cell, ok bool) {
	se.mu.RLock()
	defer se.mu.RUnlock()
	c := se.Emulator.ScrollbackCellAt(x, y)
	if c == nil {
		return uv.Cell{}, false
	}
	return *c, true
}

// RowText returns the text content of live-screen row y, cols wide, with
// empty cells rendered as a space. The whole row is read under a SINGLE lock
// acquisition, so the returned string cannot observe a torn write from a
// concurrent Write call — including one that rewrites many cells at once via
// a scroll or delete-line operation (initech ini-wizq). Prefer this over a
// per-cell CellValueAt loop when reading a full row: one lock instead of
// `cols` locks, and no window between cells for the row's content to change
// out from under the reader.
func (se *SafeEmulator) RowText(y, cols int) string {
	se.mu.RLock()
	defer se.mu.RUnlock()
	var sb strings.Builder
	for col := 0; col < cols; col++ {
		cell := se.Emulator.CellAt(col, y)
		if cell != nil && cell.Content != "" {
			sb.WriteString(cell.Content)
		} else {
			sb.WriteByte(' ')
		}
	}
	return sb.String()
}

// SendKey sends a key event to the emulator in a concurrency-safe manner.
//
// THE LOCK COVERS THE ENCODING, NOT THE PIPE WRITE (initech ini-psjt). The
// input pipe is unbuffered: a write completes only when something reads the
// other end. Holding se.mu across it meant that whenever the pipe's reader
// stalled, this goroutine sat on the lock indefinitely and every reader and
// writer of the emulator queued behind a single keystroke -- in initech, the
// goroutine feeding the emulator from the PTY (so the child stopped being
// drained, which is what kept the pipe's reader stalled) and then the UI's
// main loop, for 30 hours. Encoding is a read of emulator state, so it takes
// the read lock; the write touches no emulator state and takes none.
func (se *SafeEmulator) SendKey(key uv.KeyEvent) {
	se.mu.RLock()
	seq, ok := se.Emulator.keySequence(key)
	se.mu.RUnlock()
	if ok {
		io.WriteString(se.Emulator.pw, seq) //nolint:errcheck,gosec
	}
}

// SendMouse sends a mouse event to the emulator in a concurrency-safe manner.
// Lock covers the encoding only; see SendKey.
func (se *SafeEmulator) SendMouse(mouse uv.MouseEvent) {
	se.mu.RLock()
	seq, ok := se.Emulator.mouseSequence(mouse)
	se.mu.RUnlock()
	if ok {
		_, _ = io.WriteString(se.Emulator.pw, seq)
	}
}

// SendText sends text input to the emulator in a concurrency-safe manner.
//
// No lock: a plain pipe write reads no emulator state, and holding the lock
// across a write that can block is the inversion SendKey describes.
func (se *SafeEmulator) SendText(text string) {
	se.Emulator.SendText(text)
}

// Paste pastes text into the emulator in a concurrency-safe manner.
// Lock covers the bracketed-paste mode read only; see SendKey.
func (se *SafeEmulator) Paste(text string) {
	se.mu.RLock()
	seq := se.Emulator.pasteSequence(text)
	se.mu.RUnlock()
	_, _ = io.WriteString(se.Emulator.pw, seq)
}

// TryRLock acquires the read lock only if it is free right now, and reports
// whether it did. Pair with RUnlock. For callers that must never wait on the
// emulator -- initech's UI main loop -- who then read through the embedded
// Emulator's UNLOCKED methods inside the region: a second RLock behind a queued
// writer would deadlock, so nothing inside the region may take this lock again.
func (se *SafeEmulator) TryRLock() bool { return se.mu.TryRLock() }

// RUnlock releases a read lock taken with TryRLock.
func (se *SafeEmulator) RUnlock() { se.mu.RUnlock() }

// TryLock acquires the WRITE lock only if it is free right now, and reports
// whether it did. Pair with Unlock. Same contract as TryRLock: inside the
// region read and mutate through the embedded Emulator's unlocked methods.
func (se *SafeEmulator) TryLock() bool { return se.mu.TryLock() }

// Lock acquires the write lock, waiting for it. For callers that may wait on
// the emulator (never the UI main loop). Pair with Unlock.
func (se *SafeEmulator) Lock() { se.mu.Lock() }

// Unlock releases a write lock taken with TryLock or Lock.
func (se *SafeEmulator) Unlock() { se.mu.Unlock() }

// TryRows returns every screen row's text, or false WITHOUT BLOCKING when the
// emulator's lock is held.
//
// For callers that must never wait on an emulator -- initech's UI main loop
// reads every pane's screen once a second, and a pane whose lock is held by a
// stalled writer must cost that loop nothing (ini-psjt). One TryRLock covers
// all rows on purpose: RWMutex prefers a queued writer, so a caller that held
// the read lock and then called RowText (which takes it again) would deadlock
// against any writer that arrived in between.
func (se *SafeEmulator) TryRows() ([]string, bool) {
	if !se.mu.TryRLock() {
		return nil, false
	}
	defer se.mu.RUnlock()
	cols, height := se.Emulator.Width(), se.Emulator.Height()
	rows := make([]string, height)
	var sb strings.Builder
	for y := 0; y < height; y++ {
		sb.Reset()
		for col := 0; col < cols; col++ {
			cell := se.Emulator.CellAt(col, y)
			if cell != nil && cell.Content != "" {
				sb.WriteString(cell.Content)
			} else {
				sb.WriteByte(' ')
			}
		}
		rows[y] = sb.String()
	}
	return rows, true
}

// SetForegroundColor sets the foreground color in a concurrency-safe manner.
func (se *SafeEmulator) SetForegroundColor(color color.Color) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetForegroundColor(color)
}

// SetBackgroundColor sets the background color in a concurrency-safe manner.
func (se *SafeEmulator) SetBackgroundColor(color color.Color) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetBackgroundColor(color)
}

// SetCursorColor sets the cursor color in a concurrency-safe manner.
func (se *SafeEmulator) SetCursorColor(color color.Color) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetCursorColor(color)
}

// SetIndexedColor sets an indexed color in a concurrency-safe manner.
func (se *SafeEmulator) SetIndexedColor(index int, color color.Color) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetIndexedColor(index, color)
}

// IndexedColor retrieves an indexed color in a concurrency-safe manner.
func (se *SafeEmulator) IndexedColor(index int) color.Color {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.IndexedColor(index)
}

// Touched returns the touched lines in a concurrency-safe manner.
func (se *SafeEmulator) Touched() []*uv.LineData {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.Touched()
}

// Height returns the height of the emulator in a concurrency-safe manner.
func (se *SafeEmulator) Height() int {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.Height()
}

// Width returns the width of the emulator in a concurrency-safe manner.
func (se *SafeEmulator) Width() int {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.Width()
}

// ForegroundColor returns the foreground color in a concurrency-safe manner.
func (se *SafeEmulator) ForegroundColor() color.Color {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.ForegroundColor()
}

// BackgroundColor returns the background color in a concurrency-safe manner.
func (se *SafeEmulator) BackgroundColor() color.Color {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.BackgroundColor()
}

// CursorColor returns the cursor color in a concurrency-safe manner.
func (se *SafeEmulator) CursorColor() color.Color {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.CursorColor()
}

// CursorPosition returns the cursor position in a concurrency-safe manner.
func (se *SafeEmulator) CursorPosition() uv.Position {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.CursorPosition()
}

// Draw draws the emulator's content onto a given surface in a concurrency-safe manner.
func (se *SafeEmulator) Draw(s uv.Screen, a uv.Rectangle) {
	se.mu.RLock()
	defer se.mu.RUnlock()
	se.Emulator.Draw(s, a)
}

// Scrollback returns the scrollback buffer in a concurrency-safe manner.
func (se *SafeEmulator) Scrollback() *Scrollback {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.Scrollback()
}

// ScrollbackLen returns the number of lines in the scrollback buffer in a concurrency-safe manner.
func (se *SafeEmulator) ScrollbackLen() int {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.ScrollbackLen()
}

// ScrollbackCellAt returns a cell from the scrollback buffer in a concurrency-safe manner.
func (se *SafeEmulator) ScrollbackCellAt(x, y int) *uv.Cell {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.ScrollbackCellAt(x, y)
}

// SetScrollbackSize sets the scrollback buffer size in a concurrency-safe manner.
func (se *SafeEmulator) SetScrollbackSize(maxLines int) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetScrollbackSize(maxLines)
}

// ClearScrollback clears the scrollback buffer in a concurrency-safe manner.
func (se *SafeEmulator) ClearScrollback() {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.ClearScrollback()
}

// IsAltScreen returns whether in alternate screen mode in a concurrency-safe manner.
func (se *SafeEmulator) IsAltScreen() bool {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.IsAltScreen()
}
