package sim

import (
	"fmt"
	"strings"
	"time"
)

// recentEvents is how many notes a Failure keeps.
const recentEvents = 40

// note is something that happened during an event. Its text is made only if it
// ends up in a Failure, since most runs do not fail.
type note struct {
	event int
	at    time.Duration
	what  any
}

func (c *Cluster) note(what any) {
	if len(c.recent) == recentEvents {
		c.recent = append(c.recent[:0], c.recent[1:]...)
	}
	c.recent = append(c.recent, note{c.events, c.Now(), what})
}

// Failure says how a run failed. The same scenario, configuration and seed give
// an equal Failure on the same code.
type Failure struct {
	Seed   uint64        `json:"seed"`
	Event  int           `json:"event"` // events run so far, the failing one included
	At     time.Duration `json:"at_ns"`
	Reason string        `json:"reason"`
	// Waiting is the condition the scenario had not reached yet, if any.
	Waiting string `json:"waiting_for,omitempty"`
	// Recent is what happened last, oldest first.
	Recent []string `json:"recent"`
}

func (f *Failure) Error() string {
	waiting := ""
	if f.Waiting != "" {
		waiting = " (while waiting for " + f.Waiting + ")"
	}
	return fmt.Sprintf("seed %d, event %d, at %v: %s%s\nlast events:\n  %s",
		f.Seed, f.Event, f.At, f.Reason, waiting, strings.Join(f.Recent, "\n  "))
}

// fail describes the current moment as a Failure.
func (c *Cluster) fail(format string, args ...any) *Failure {
	f := &Failure{Seed: c.seed, Event: c.events, At: c.Now(), Reason: fmt.Errorf(format, args...).Error()}
	for _, n := range c.recent {
		what := fmt.Sprint(n.what)
		if _, timed := n.what.(NetworkEvent); !timed { // that one prints its own time
			what = fmt.Sprintf("%v %s", n.at, what)
		}
		f.Recent = append(f.Recent, fmt.Sprintf("#%d %s", n.event, what))
	}
	return f
}

// Reach is RunUntil for a condition that must come true: running out of time is
// a Failure too. what names the condition in it.
func (c *Cluster) Reach(what string, limit time.Duration, done func() bool) error {
	ok, err := c.RunUntil(limit, done)
	if f, isFailure := err.(*Failure); isFailure { //nolint:errorlint // RunUntil does not wrap it
		f.Waiting = what
		return f
	}
	if !ok {
		f := c.fail("not reached within %v; elections: %v", limit, c.elections)
		f.Waiting = what
		return f
	}
	return nil
}
