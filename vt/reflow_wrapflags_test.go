package vt

import (
	"fmt"
	"strings"
	"testing"
)

// Regression tests for initech ini-c8c0 (eng2 hunt FINDINGS 1-2): two
// independent defects left stale Screen.wrappedRows flags in place, which
// Scrollback.Reflow then used to join UNRELATED scrollback lines into one
// logical line and re-chop them -- silently and irreversibly merging
// distinct agent output into a single garbled row.
//
// All five tests share one oracle: write 6 short, non-wrapping lines
// ("L0".."L5"), scroll them into scrollback, then trigger a width change
// (which invokes Reflow). Correct behavior is that each stays on its own
// scrollback row. A CONTROL variant with no intervening operation confirms
// the oracle itself is sound before each defect-triggering variant is run.

// scrollbackRowStrings renders every scrollback row as a string, oldest
// first, for assertions.
func scrollbackRowStrings(e *Emulator) []string {
	sb := e.Scrollback()
	if sb == nil {
		return nil
	}
	out := make([]string, 0, sb.Len())
	for y := 0; y < sb.Len(); y++ {
		var b strings.Builder
		for _, c := range sb.Line(y) {
			b.WriteString(c.Content)
		}
		out = append(out, b.String())
	}
	return out
}

// joinedShortLines returns the first scrollback row that contains more than
// one of the L0.."L5" markers -- proof that distinct lines were merged.
func joinedShortLines(rows []string) string {
	for _, s := range rows {
		if strings.Contains(s, "L0") && strings.Contains(s, "L1") {
			return s
		}
	}
	return ""
}

// writeShortLinesAndReflow writes 6 short non-wrapping lines, scrolls them
// off into scrollback with more newlines, then triggers Reflow via a width
// change, returning the resulting scrollback rows.
func writeShortLinesAndReflow(e *Emulator, newWidth, height int) []string {
	for i := 0; i < 6; i++ {
		e.WriteString(fmt.Sprintf("L%d\r\n", i))
	}
	for i := 0; i < 12; i++ {
		e.WriteString("\r\n")
	}
	e.Resize(newWidth, height)
	return scrollbackRowStrings(e)
}

// TestReflowWrapFlags_Control_ShortLinesStaySeparate is the CONTROL: with no
// shrink/grow, no erase, and no reset, 6 short lines must never merge. This
// isolates each defect below as the actual cause, not an artifact of the
// oracle.
func TestReflowWrapFlags_Control_ShortLinesStaySeparate(t *testing.T) {
	e := NewEmulator(10, 8)
	e.WriteString(strings.Repeat("X", 75)) // one long autowrapping line
	e.WriteString("\r\n")

	rows := writeShortLinesAndReflow(e, 120, 8)
	if j := joinedShortLines(rows); j != "" {
		t.Fatalf("CONTROL unexpectedly joined lines: %q\nall rows=%q", j, rows)
	}
}

// TestReflowWrapFlags_DefectA_ShrinkThenGrowWithinCap reproduces the dead
// zeroing branch in Screen.Resize: oldH was captured AFTER the reslice, so
// growing back within the slice's existing capacity surfaced stale
// wrappedRows=true flags from before the shrink.
func TestReflowWrapFlags_DefectA_ShrinkThenGrowWithinCap(t *testing.T) {
	e := NewEmulator(10, 8)
	e.WriteString(strings.Repeat("X", 75)) // marks several rows wrapped
	e.Resize(10, 2)                        // shrink to height 2 (cap stays >= 8):
	// rows 0-1 stay "in view" through the shrink -- their content is
	// unchanged, so their (possibly true) flags are still accurate and
	// correctly untouched.
	e.Resize(10, 8) // grow back within cap: rows 2-7 are the "recycled
	// tail" this defect is about -- exposed again with whatever stale data
	// happened to be in the underlying array.

	// Position the cursor at row 2 (0-indexed), the first row of the
	// recycled tail, so the write loop below exercises exactly that range.
	// Rows 0-1 are deliberately left untouched here: overwriting live,
	// never-erased row content without a prior erase is a separate,
	// consciously out-of-scope gap (see the PLAN comment on ini-c8c0), not
	// what this defect's fix addresses.
	e.WriteString("\x1b[3;1H") // CUP row 3 (1-indexed) = row index 2, col 0

	rows := writeShortLinesAndReflow(e, 120, 8)
	if j := joinedShortLines(rows); j != "" {
		t.Errorf("DEFECT A: shrink-then-grow left stale wrap flags, joined: %q\nall rows=%q", j, rows)
	}
}

// TestReflowWrapFlags_DefectB_EraseScreenThenReprint reproduces
// clearRowWrapped never being wired into the erase paths: ED case 2 (ESC[H
// ESC[2J, erase screen) reuses rows without clearing their wrap flags.
func TestReflowWrapFlags_DefectB_EraseScreenThenReprint(t *testing.T) {
	e := NewEmulator(10, 8)
	e.WriteString(strings.Repeat("X", 75))
	e.WriteString("\x1b[H\x1b[2J") // home + erase entire screen

	rows := writeShortLinesAndReflow(e, 120, 8)
	if j := joinedShortLines(rows); j != "" {
		t.Errorf("DEFECT B (ED): erase-screen left stale wrap flags, joined: %q\nall rows=%q", j, rows)
	}
}

// TestReflowWrapFlags_DefectB_PerRowEraseLineRedraw is PM's priority
// repro: a per-row ESC[2K redraw, which is exactly what Claude Code emits
// while streaming a response or drawing an AskUserQuestion modal. This
// needs NO height change at all -- only ordinary agent output plus a width
// change -- making it the wider-blast-radius half of Defect B.
func TestReflowWrapFlags_DefectB_PerRowEraseLineRedraw(t *testing.T) {
	e := NewEmulator(10, 8)
	e.WriteString(strings.Repeat("X", 75)) // marks rows wrapped
	for row := 1; row <= 8; row++ {
		e.WriteString(fmt.Sprintf("\x1b[%d;1H\x1b[2K", row)) // move to row, erase entire line
	}
	e.WriteString("\x1b[1;1H")

	rows := writeShortLinesAndReflow(e, 120, 8)
	if j := joinedShortLines(rows); j != "" {
		t.Errorf("DEFECT B (EL, live-region redraw shape): joined: %q\nall rows=%q", j, rows)
	}
}

// TestReflowWrapFlags_DefectC_FullResetLeavesStaleFlags reproduces a gap
// found while auditing the full wrappedRows write-path set: Screen.Reset
// (invoked by fullReset on RIS / ESC c) calls buf.Clear() directly, bypassing
// ClearArea/FillArea entirely, and never touches wrappedRows -- so a full
// terminal reset leaves 100% of the pre-reset wrap flags in place.
func TestReflowWrapFlags_DefectC_FullResetLeavesStaleFlags(t *testing.T) {
	e := NewEmulator(10, 8)
	e.WriteString(strings.Repeat("X", 75))
	e.WriteString("\x1bc") // RIS: full terminal reset

	rows := writeShortLinesAndReflow(e, 120, 8)
	if j := joinedShortLines(rows); j != "" {
		t.Errorf("DEFECT C (RIS reset): joined: %q\nall rows=%q", j, rows)
	}
}

// TestReflowWrapFlags_DefectD_DeleteCellAtWrappedRowTail reproduces a lower-
// severity gap found in the same audit: DCH (delete character) shifts and
// blanks cells at the row's TAIL -- exactly where a genuine wrap's trigger
// content lived -- without clearing the row's wrap flag.
func TestReflowWrapFlags_DefectD_DeleteCellAtWrappedRowTail(t *testing.T) {
	e := NewEmulator(10, 8)
	e.WriteString(strings.Repeat("X", 75)) // marks rows wrapped
	// Move to the start of a wrapped row and delete characters, which
	// shifts the remaining content left and blanks the vacated tail.
	e.WriteString("\x1b[1;1H\x1b[5P") // CUP row1,col1 then DCH 5

	rows := writeShortLinesAndReflow(e, 120, 8)
	if j := joinedShortLines(rows); j != "" {
		t.Errorf("DEFECT D (DCH at wrapped row tail): joined: %q\nall rows=%q", j, rows)
	}
}
