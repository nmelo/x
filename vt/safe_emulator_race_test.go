package vt

import (
	"testing"
	"time"
)

// Regression tests for initech ini-xss5: SafeEmulator.Read's doc comment used
// to claim concurrency safety it did not provide, and e.closed was a plain
// unsynchronized bool read by Read/Write and written by Close.
//
// THE OBVIOUS "FIX" IS WRONG. Adding se.mu to Read deadlocks: Write holds
// se.mu for its entire (possibly blocking) body, and a DA/DSR/cursor-position
// response is written into e.pw synchronously from inside Write's ANSI
// dispatch (handlers.go, the 'n' CSI handler). That write blocks until Read
// drains it. If Read also took se.mu, Write could never be unblocked by a
// Read that can't acquire the very lock Write holds. See
// TestSafeEmulator_ReadStaysLockFreeAgainstConcurrentWrite below, and do not
// "fix" this by adding the lock.

// TestSafeEmulator_CloseIsRaceFreeAgainstConcurrentRead exercises e.closed
// under go test -race with Read and Close running concurrently. The oracle
// is the race detector: on unpatched code (closed bool) this reports a race
// between Close's write and Read's read of the same field.
func TestSafeEmulator_CloseIsRaceFreeAgainstConcurrentRead(t *testing.T) {
	se := NewSafeEmulator(80, 24)

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 64)
		for {
			if _, err := se.Read(buf); err != nil {
				return
			}
		}
	}()

	se.Close()

	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Read() goroutine never observed Close(); expected io.EOF once the response pipe is closed")
	}
}

// TestSafeEmulator_ReadStaysLockFreeAgainstConcurrentWrite drives a cursor-
// position-report query through Write while a concurrent Read drains the
// response, both gated by a short timeout instead of a bare WaitGroup.Wait so
// a regression fails fast and loud rather than hanging the test binary. If
// Read is ever changed to take se.mu, Write blocks forever waiting for a Read
// that can never acquire the lock, and this test fails within the timeout
// instead of silently freezing every TUI app that queries cursor position on
// startup. See ini-xss5 -- do not add se.mu to Read to "fix" this bug.
func TestSafeEmulator_ReadStaysLockFreeAgainstConcurrentWrite(t *testing.T) {
	se := NewSafeEmulator(80, 24)

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 64)
		for {
			if _, err := se.Read(buf); err != nil {
				return
			}
		}
	}()

	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		// Cursor Position Report query (ansi.DSR, param 6). The handler
		// writes the response into e.pw synchronously from inside this
		// Write call, and that write blocks until Read drains it.
		_, _ = se.Write([]byte("\x1b[6n"))
	}()

	select {
	case <-writeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Write() deadlocked waiting for a concurrent Read() to drain a cursor-position-report response -- did Read() start taking se.mu? It must stay lock-free; see ini-xss5")
	}

	se.Close()

	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Read() goroutine never exited after Close()")
	}
}
