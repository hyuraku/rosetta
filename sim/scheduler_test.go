package sim

import (
	"math"
	"slices"
	"testing"
	"time"
)

// firing records which event ran and the virtual time it observed.
type firing struct {
	name string
	at   time.Duration
}

// The completion criterion of Step 1 in
// docs/deterministic-simulation-testing-plan.md: A(10ms), B(5ms), C(10ms),
// registered in that order, always run as B, A, C.
func TestEventsRunInTimeThenRegistrationOrder(t *testing.T) {
	s := NewScheduler()
	var got []firing
	record := func(name string) func() {
		return func() { got = append(got, firing{name, s.Now()}) }
	}

	s.After(10*time.Millisecond, record("A"))
	s.After(5*time.Millisecond, record("B"))
	s.After(10*time.Millisecond, record("C"))
	s.Run()

	want := []firing{
		{"B", 5 * time.Millisecond},
		{"A", 10 * time.Millisecond},
		{"C", 10 * time.Millisecond},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("firings = %v, want %v", got, want)
	}
}

// container/heap is not stable, and three events are too few to expose that
// reliably. Enough simultaneous events do.
func TestSimultaneousEventsKeepRegistrationOrder(t *testing.T) {
	const events = 100
	s := NewScheduler()
	var got []int
	for i := range events {
		s.After(time.Millisecond, func() { got = append(got, i) })
	}
	s.Run()

	if len(got) != events || !slices.IsSorted(got) {
		t.Fatalf("simultaneous events ran as %v, want registration order", got)
	}
}

// An event scheduled from inside a callback is relative to that callback's
// virtual time, and joins the back of the line at that instant.
func TestEventsScheduledByCallbacks(t *testing.T) {
	s := NewScheduler()
	var got []firing
	record := func(name string) { got = append(got, firing{name, s.Now()}) }

	s.After(time.Millisecond, func() {
		record("first")
		s.After(0, func() { record("same instant") })
		s.After(2*time.Millisecond, func() { record("later") })
	})
	s.After(time.Millisecond, func() { record("second") })
	s.Run()

	want := []firing{
		{"first", time.Millisecond},
		{"second", time.Millisecond},
		{"same instant", time.Millisecond},
		{"later", 3 * time.Millisecond},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("firings = %v, want %v", got, want)
	}
}

// Were the scheduler to wait for real time, this would hit the test timeout.
func TestVirtualTimeDoesNotWait(t *testing.T) {
	const year = 365 * 24 * time.Hour
	s := NewScheduler()
	s.After(year, func() {})
	s.Run()

	if s.Now() != year {
		t.Fatalf("Now() = %v, want %v", s.Now(), year)
	}
}

func TestStepRunsOneEvent(t *testing.T) {
	s := NewScheduler()
	ran := 0
	s.After(time.Millisecond, func() { ran++ })
	s.After(2*time.Millisecond, func() { ran++ })

	if !s.Step() || ran != 1 || s.Now() != time.Millisecond {
		t.Fatalf("after one Step: ran = %d, Now() = %v, want 1 event at 1ms", ran, s.Now())
	}
	if !s.Step() || ran != 2 {
		t.Fatalf("after two Steps: ran = %d, want 2", ran)
	}
	if s.Step() {
		t.Fatal("Step() on an empty queue = true, want false")
	}
	if s.Now() != 2*time.Millisecond {
		t.Fatalf("an empty Step moved the clock to %v, want 2ms", s.Now())
	}
}

func TestSchedulingInThePastPanics(t *testing.T) {
	tests := []struct {
		name  string
		delay time.Duration
	}{
		{"negative delay", -time.Nanosecond},
		{"overflowing delay", math.MaxInt64},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScheduler()
			s.After(time.Millisecond, func() {})
			s.Run()

			defer func() {
				if recover() == nil {
					t.Fatalf("After(%d) did not panic", tt.delay)
				}
			}()
			s.After(tt.delay, func() {})
		})
	}
}
