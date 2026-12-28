package raft

import (
	"context"
	"math/rand"
	"time"
)

// Runtime is everything a node takes from its surroundings besides RPCs and
// storage: the clock, timers, randomness and goroutines. A node built without
// one uses the real thing. The simulator (package sim) supplies its own, so
// that a seed decides the order of everything that happens.
//
// A node with a Runtime is event-driven: it does not start the two goroutines
// that otherwise live as long as the node (RaftNode.run and applier), because
// they wait on channels where a simulator cannot see them waiting. Timers call
// the same handlers directly instead.
//
// Go and AfterFunc are called with rs.mu held, so neither may run its function
// before returning.
type Runtime interface {
	Now() time.Time
	// Int63n returns a random number in [0, n).
	Int63n(n int64) int64
	Go(fn func())
	AfterFunc(d time.Duration, fn func()) Timer
	// WithTimeout returns the context for one RPC that may take up to d.
	WithTimeout(d time.Duration) (context.Context, context.CancelFunc)
}

// Timer is the part of *time.Timer that a node uses.
type Timer interface {
	Reset(d time.Duration) bool
	Stop() bool
}

// WithRuntime makes a node event-driven on r. It is meant for simulation.
func WithRuntime(r Runtime) Option {
	return func(rs *RaftState) {
		rs.runtime = r
	}
}

// The methods below are the only places in this package that may touch real
// time, randomness or the go statement.

func (rs *RaftState) now() time.Time {
	if rs.runtime != nil {
		return rs.runtime.Now()
	}
	return time.Now()
}

func (rs *RaftState) int63n(n int64) int64 {
	if rs.runtime != nil {
		return rs.runtime.Int63n(n)
	}
	//nolint:gosec // G404: election timeout jitter does not need a crypto RNG
	return rand.Int63n(n)
}

func (rs *RaftState) goFunc(fn func()) {
	if rs.runtime != nil {
		rs.runtime.Go(fn)
		return
	}
	go fn()
}

func (rs *RaftState) withTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	if rs.runtime != nil {
		return rs.runtime.WithTimeout(d)
	}
	return context.WithTimeout(context.Background(), d)
}

// startElectionTimer arms the election timer for the first time. Only the real
// timer has a channel; an event-driven node is called back instead.
func (rs *RaftState) startElectionTimer() {
	if rs.runtime != nil {
		rs.electionTimer = rs.runtime.AfterFunc(rs.electionTimeout, func() {
			if rs.onElectionTimeout != nil && !rs.stopping() {
				rs.onElectionTimeout()
			}
		})
		return
	}
	timer := time.NewTimer(rs.electionTimeout)
	rs.electionTimer, rs.electionTimerC = timer, timer.C
}

func (rs *RaftState) stopping() bool {
	select {
	case <-rs.stopCh:
		return true
	default:
		return false
	}
}

// runOnEvents is the event-driven counterpart of run: the same two handlers,
// called by timers rather than by a loop.
func (rn *RaftNode) runOnEvents() {
	rn.state.onElectionTimeout = rn.handleElectionTimeout

	interval := rn.state.HeartbeatInterval()
	var ticker Timer
	ticker = rn.state.runtime.AfterFunc(interval, func() {
		if rn.state.stopping() {
			return
		}
		rn.handleTick()
		ticker.Reset(interval)
	})
}
