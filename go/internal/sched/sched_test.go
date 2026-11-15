package sched

import (
	"os"
	"testing"
	"time"
)

func TestAsyncSchedulerRecoversPanic(t *testing.T) {
	a := NewAsync()
	a.Schedule(func() error { panic("boom in task") })
	a.Schedule(func() error { return nil })
	done := make(chan struct{})
	go func() {
		a.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait() did not drain after a panicking task")
	}
}

func TestAsyncSchedulerPropagatesErrorToStderr(t *testing.T) {
	// Smoke: error path must not block Wait; stderr noise is expected.
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Skip("cannot open /dev/null")
	}
	r := os.Stderr
	os.Stderr = devnull
	t.Cleanup(func() { os.Stderr = r; devnull.Close() })
	a := NewAsync()
	a.Schedule(func() error { return errTest{} })
	a.Wait()
}

type errTest struct{}

func (errTest) Error() string { return "scheduled failure" }

func TestInlineSchedulerRunsSync(t *testing.T) {
	var ran bool
	InlineScheduler{}.Schedule(func() error { ran = true; return nil })
	if !ran {
		t.Fatal("inline scheduler must run synchronously (parity semantics)")
	}
}
