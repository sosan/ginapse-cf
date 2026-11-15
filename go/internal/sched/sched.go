// Package sched — schedulers (src/adapters/local/AsyncScheduler.ts).
//
// AsyncScheduler — fire-and-forget goroutine per task, exactly like the TS
// local/self-hosted adapter (`fn().catch(err => console.error(...))`).
// Wait() drains pending tasks on shutdown so nothing is lost mid-flight.
package sched

import (
	"fmt"
	"os"
	"runtime/debug"
	"sync"
)

type AsyncScheduler struct {
	wg sync.WaitGroup
}

func NewAsync() *AsyncScheduler { return &AsyncScheduler{} }

// Schedule runs fn in a goroutine; errors go to stderr (TS parity:
// console.error("[ginapse/scheduler]", err)).
//
// A panic inside a task is recovered and logged with its stack — in TS an
// uncaught promise rejection never kills the process, and neither should a
// panicking background embed/consolidation here (the goroutine would take
// the whole binary down mid-request otherwise).
func (a *AsyncScheduler) Schedule(fn func() error) {
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				fmt.Fprintf(os.Stderr, "[ginapse/scheduler] panic recovered: %v\n%s", r, debug.Stack())
			}
		}()
		if err := fn(); err != nil {
			fmt.Fprintln(os.Stderr, "[ginapse/scheduler]", err)
		}
	}()
}

// Wait drains all pending tasks (graceful shutdown).
func (a *AsyncScheduler) Wait() { a.wg.Wait() }

// InlineScheduler — synchronous execution (fixture/parity semantics:
// tasks must complete before the next dispatch, and panics must propagate
// to the parity harness exactly like a synchronous TS throw). Lives here so
// cmd no longer defines its own.
type InlineScheduler struct{}

func (InlineScheduler) Schedule(fn func() error) { _ = fn() }
