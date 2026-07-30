package vt

import (
	"image/color"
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
func (se *SafeEmulator) SendKey(key uv.KeyEvent) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SendKey(key)
}

// SendMouse sends a mouse event to the emulator in a concurrency-safe manner.
func (se *SafeEmulator) SendMouse(mouse uv.MouseEvent) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SendMouse(mouse)
}

// SendText sends text input to the emulator in a concurrency-safe manner.
func (se *SafeEmulator) SendText(text string) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SendText(text)
}

// Paste pastes text into the emulator in a concurrency-safe manner.
func (se *SafeEmulator) Paste(text string) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.Paste(text)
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
