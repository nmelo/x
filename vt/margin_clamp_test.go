package vt

import (
	"fmt"
	"testing"
)

// These tests reproduce initech ini-w6z: a RemotePane emulator is constructed
// 80x24, but the RingBuf replay it parses was produced by a ~53-row terminal.
// The replay carries scroll-region operations sized for the taller screen
// (e.g. "CSI 1;53r"). An emulator is a parser of input it does not control:
// NO byte sequence may index the buffer out of bounds. Oversized margins must
// clamp to the buffer dimensions, exactly as a real terminal clamps DECSTBM.
//
// Crash shape (initech .initech/crash.log, v2.7.3 2026-08-13):
//
//	panic: runtime error: index out of range [24] with length 24
//	ultraviolet.(*Buffer).DeleteLineArea
//	x/vt.(*Screen).DeleteLine <- ScrollUp <- CSI S handler <- Emulator.Write

// crashLogReplay is the minimal byte sequence with the crash.log's exact
// shape: a DECSTBM sized for a 53-row terminal, content, then CSI 4 S
// (scroll up 4) landing in a 24-row emulator.
func crashLogReplay() []string {
	seq := []string{"\x1b[1;53r"} // DECSTBM for a 53-row screen
	for i := 0; i < 30; i++ {
		seq = append(seq, fmt.Sprintf("line %d\r\n", i))
	}
	seq = append(seq, "\x1b[4S") // CSI S = SU 4, the crashing frame
	return seq
}

// TestOversizedDECSTBMClampsToScreen verifies that a bottom margin beyond the
// screen height clamps to the buffer bounds rather than being stored raw.
func TestOversizedDECSTBMClampsToScreen(t *testing.T) {
	term := newTestTerminal(t, 80, 24)
	term.WriteString("\x1b[1;53r")

	region := term.scr.ScrollRegion()
	if region.Max.Y != 24 {
		t.Errorf("scroll region bottom = %d, want clamped to screen height 24", region.Max.Y)
	}
	if !region.In(term.scr.Bounds()) {
		t.Errorf("scroll region %v exceeds screen bounds %v", region, term.scr.Bounds())
	}
}

// TestOversizedReplayScrollUpDoesNotPanic replays the crash.log sequence
// shape into an undersized emulator. Before the clamp fix this panics with
// "index out of range [24] with length 24" in ultraviolet Buffer.DeleteLineArea.
func TestOversizedReplayScrollUpDoesNotPanic(t *testing.T) {
	term := newTestTerminal(t, 80, 24)
	for _, s := range crashLogReplay() {
		term.WriteString(s)
	}
}

// TestOversizedMarginsGeometryOpsDoNotPanic sweeps every geometry operation
// that consumes the scroll region, under margins oversized on both axes.
// This is the sibling audit as a test: the invariant is the region, so every
// consumer must be safe, not just the one indexer in the crash stack.
func TestOversizedMarginsGeometryOpsDoNotPanic(t *testing.T) {
	ops := []struct {
		name string
		seq  string
	}{
		{"SU scroll up", "\x1b[4S"},
		{"SD scroll down", "\x1b[4T"},
		{"IL insert line", "\x1b[4L"},
		{"DL delete line", "\x1b[4M"},
		{"ICH insert cell", "\x1b[4@"},
		{"DCH delete cell", "\x1b[4P"},
		{"ED erase display", "\x1b[2J"},
		{"EL erase line", "\x1b[2K"},
		{"CUP beyond screen", "\x1b[53;120H"},
		{"VPA beyond screen", "\x1b[53d"},
		{"CHA beyond screen", "\x1b[120G"},
	}
	for _, op := range ops {
		t.Run(op.name, func(t *testing.T) {
			term := newTestTerminal(t, 80, 24)
			// Oversized vertical margins (53-row replay into 24 rows).
			term.WriteString("\x1b[1;53r")
			// Oversized horizontal margins (DECSLRM requires mode 69).
			term.WriteString("\x1b[?69h\x1b[1;120s")
			for i := 0; i < 30; i++ {
				term.WriteString(fmt.Sprintf("line %d\r\n", i))
			}
			term.WriteString(op.seq)
		})
	}
}

// TestOversizedDECSLRMClampsToScreen verifies the X-axis twin of the DECSTBM
// defect: a right margin beyond the screen width clamps to the buffer width.
func TestOversizedDECSLRMClampsToScreen(t *testing.T) {
	term := newTestTerminal(t, 80, 24)
	term.WriteString("\x1b[?69h") // enable left/right margin mode
	term.WriteString("\x1b[1;120s")

	region := term.scr.ScrollRegion()
	if region.Max.X != 80 {
		t.Errorf("scroll region right = %d, want clamped to screen width 80", region.Max.X)
	}
}
