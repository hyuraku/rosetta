// Package sim holds the building blocks for deterministic simulation testing:
// code that runs in virtual time, so that one seed always produces one order
// of events. See docs/deterministic-simulation-testing-plan.md.
package sim

import (
	"container/heap"
	"fmt"
	"time"
)

// Scheduler is a virtual clock and the queue of events waiting on it. Time
// moves only when an event runs, straight to that event's due time.
//
// Callbacks run one at a time on the goroutine that calls Step or Run, and may
// schedule further events. A Scheduler is deliberately not safe for concurrent
// use: letting goroutines race to schedule would let the Go runtime, rather
// than the seed, decide the order of events.
type Scheduler struct {
	now     time.Duration
	nextSeq uint64
	queue   eventQueue
}

// NewScheduler returns a Scheduler at virtual time zero with no events.
func NewScheduler() *Scheduler {
	return &Scheduler{}
}

// Now returns the virtual time elapsed since the simulation started.
func (s *Scheduler) Now() time.Duration {
	return s.now
}

// After schedules run to be called once delay has passed in virtual time. A
// zero delay means "at this instant, after everything already due". It panics
// if the event would be due in the past, since the clock cannot go back.
func (s *Scheduler) After(delay time.Duration, run func()) {
	at := s.now + delay
	if at < s.now { // a negative delay, or one that overflows
		panic(fmt.Sprintf("sim: delay %v at %v is due in the past", delay, s.now))
	}
	heap.Push(&s.queue, &event{at: at, seq: s.nextSeq, run: run})
	s.nextSeq++
}

// Step advances the clock to the next event and runs it. It reports false,
// leaving the clock alone, when no event is waiting.
func (s *Scheduler) Step() bool {
	if len(s.queue) == 0 {
		return false
	}
	next := heap.Pop(&s.queue).(*event)
	s.now = next.at
	next.run()
	return true
}

// StepUntil runs the next event if it is due by deadline. Otherwise it moves the
// clock to deadline, or leaves it if already past, and reports false.
func (s *Scheduler) StepUntil(deadline time.Duration) bool {
	if len(s.queue) > 0 && s.queue[0].at <= deadline {
		return s.Step()
	}
	s.now = max(s.now, deadline)
	return false
}

// Run steps until no event is waiting. It does not return if events keep
// scheduling more events; drive those simulations with Step.
func (s *Scheduler) Run() {
	for s.Step() {
	}
}

type event struct {
	at  time.Duration
	seq uint64 // registration order, which breaks ties between equal times
	run func()
}

// eventQueue is a container/heap ordered by due time, then registration order.
type eventQueue []*event

func (q eventQueue) Len() int { return len(q) }

func (q eventQueue) Less(i, j int) bool {
	if q[i].at != q[j].at {
		return q[i].at < q[j].at
	}
	return q[i].seq < q[j].seq
}

func (q eventQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }

func (q *eventQueue) Push(x any) { *q = append(*q, x.(*event)) }

func (q *eventQueue) Pop() any {
	old := *q
	last := len(old) - 1
	popped := old[last]
	old[last] = nil // let the event be collected
	*q = old[:last]
	return popped
}
