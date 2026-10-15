package vt

import (
	"fmt"
	"strings"
	"testing"
)

// initech ini-pqdy.9: the alternate (fullscreen) screen keeps no scrollback.
// Nothing reads it (Emulator.Scrollback returns the main screen's, and a
// fullscreen program owns its own wheel), so a fullscreen pane that scrolled
// or cleared filled a hidden buffer toward the same 10,000-line ceiling as a
// main-screen pane.

func feedLines(e *Emulator, prefix string, n int) {
	for i := 0; i < n; i++ {
		e.Write([]byte(fmt.Sprintf("%s %04d %s\r\n", prefix, i, strings.Repeat("x", 30))))
	}
}

func scrollbackText(sb *Scrollback) []string {
	if sb == nil {
		return nil
	}
	out := make([]string, sb.Len())
	for i := range out {
		var b strings.Builder
		for _, c := range sb.Line(i) {
			b.WriteString(c.Content)
		}
		out[i] = b.String()
	}
	return out
}

func TestAltScreen_ScrollingStoresNoHistory(t *testing.T) {
	e := NewEmulator(40, 5)
	e.Write([]byte("\x1b[?1049h")) // enter the alternate screen
	if !e.IsAltScreen() {
		t.Fatal("setup: not on the alternate screen")
	}
	feedLines(e, "alt", 200)
	e.Write([]byte("\x1b[2J")) // and clear it

	if sb := e.scrs[1].Scrollback(); sb != nil && sb.Len() != 0 {
		t.Fatalf("the alternate screen stored %d lines of history nobody can read", sb.Len())
	}
}

// The twin: the same feed on the main screen is stored as before.
func TestMainScreen_ScrollingStillStoresHistory(t *testing.T) {
	e := NewEmulator(40, 5)
	feedLines(e, "main", 200)
	if got := e.ScrollbackLen(); got < 190 {
		t.Fatalf("main screen stored %d lines, want the scrolled-off ~196", got)
	}
}

// Round trip: main history survives a fullscreen program byte for byte.
func TestAltScreen_RoundTripLeavesMainHistoryUnchanged(t *testing.T) {
	e := NewEmulator(40, 5)
	feedLines(e, "main", 60)
	before := scrollbackText(e.Scrollback())
	if len(before) == 0 {
		t.Fatal("setup: no main history")
	}

	e.Write([]byte("\x1b[?1049h"))
	feedLines(e, "alt", 300)
	e.Write([]byte("\x1b[2J"))
	e.Write([]byte("\x1b[?1049l")) // leave the alternate screen

	if e.IsAltScreen() {
		t.Fatal("still on the alternate screen")
	}
	after := scrollbackText(e.Scrollback())
	if strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("main history changed across a fullscreen round trip: %d lines before, %d after", len(before), len(after))
	}
}

// Resizing while fullscreen still reflows the main screen's history.
func TestAltScreen_ResizeWhileFullscreenStillReflowsMain(t *testing.T) {
	e := NewEmulator(40, 5)
	feedLines(e, "main", 60)
	e.Write([]byte("\x1b[?1049h"))
	feedLines(e, "alt", 50)

	e.Resize(20, 5) // a 40-col line reflows into two 20-col lines

	if got := e.ScrollbackLen(); got <= 60 {
		t.Fatalf("main history did not reflow on a resize while fullscreen: %d lines", got)
	}
	if sb := e.scrs[1].Scrollback(); sb != nil && sb.Len() != 0 {
		t.Fatalf("the resize gave the alternate screen %d lines of history", sb.Len())
	}
}
