// Package sched — schedulers (src/adapters/local/AsyncScheduler.ts).
//
// AsyncScheduler — fire-and-forget goroutine per task, exactly like the TS
// local/self-hosted adapter (`fn().catch(err => console.error(...))`).
// Wait() drains pending tasks on shutdown so nothing is lost mid-flight.
package sched

import (
	"fmt"
	"os"
	"sync"
)

type AsyncScheduler struct {
	wg sync.WaitGroup
}

func NewAsync() *AsyncScheduler { return &AsyncScheduler{} }

// Schedule runs fn in a goroutine; errors go to stderr (TS parity:
// console.error("[ginapse/scheduler]", err)).
func (a *AsyncScheduler) Schedule(fn func() error) {
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		if err := fn(); err != nil {
			fmt.Fprintln(os.Stderr, "[ginapse/scheduler]", err)
		}
	}()
}

// Wait drains all pending tasks (graceful shutdown).
func (a *AsyncScheduler) Wait() { a.wg.Wait() }

// InlineScheduler — synchronous execution (fixture/parity semantics:
// tasks must complete before the next dispatch). Lives here so cmd no
// longer defines its own.
type InlineScheduler struct{}

func (InlineScheduler) Schedule(fn func() error) { _ = fn() }
