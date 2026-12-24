package sim

import (
	"io"
	"log"
	"os"
	"slices"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard) // raft logs every RPC
	os.Exit(m.Run())
}

var threeNodes = &ClusterConfig{
	NodeIDs: []string{"A", "B", "C"},
	Network: NetworkConfig{
		MinDelay: time.Millisecond,
		MaxDelay: 20 * time.Millisecond,
		DropRate: 0.05,
	},
}

// mustReach runs c until done, and fails the test on a violation or after limit.
func mustReach(t *testing.T, c *Cluster, what string, limit time.Duration, done func() bool) {
	t.Helper()
	ok, err := c.RunUntil(limit, done)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatalf("seed %d: no %s within %v; elections: %v", c.seed, what, limit, c.Elections())
	}
}

type electionRun struct {
	elections []Election
	trace     []string
}

// reelection elects a leader, isolates it until another node takes over, then
// reconnects it and lets the cluster settle.
func reelection(t *testing.T, seed uint64) electionRun {
	t.Helper()
	c := NewCluster(seed, threeNodes)
	defer c.Close()
	run := func(what string, limit time.Duration, done func() bool) {
		t.Helper()
		mustReach(t, c, what, limit, done)
	}

	run("first leader", 10*time.Second, func() bool { return len(c.elections) > 0 })
	old := c.elections[0]
	c.Isolate(old.Node)
	run("second leader", 10*time.Second, func() bool {
		last := c.elections[len(c.elections)-1]
		return last.Node != old.Node && last.Term > old.Term
	})
	c.Reconnect(old.Node)
	run("step down of the old leader", 10*time.Second, func() bool {
		term, isLeader := c.nodes[old.Node].GetState()
		return !isLeader && term > old.Term
	})
	return electionRun{c.Elections(), c.NetworkTrace()}
}

// The completion criterion of Step 3 in
// docs/deterministic-simulation-testing-plan.md. RunUntil checks every event
// for two leaders in one term.
func TestReelectionAfterIsolatingTheLeader(t *testing.T) {
	t.Parallel()
	for seed := range uint64(200) {
		reelection(t, seed)
	}
}

func TestElectionsReplayFromTheirSeed(t *testing.T) {
	t.Parallel()
	var previous []string
	for seed := range uint64(20) {
		first, second := reelection(t, seed), reelection(t, seed)
		if !slices.Equal(first.elections, second.elections) {
			t.Fatalf("seed %d elected %v, then %v", seed, first.elections, second.elections)
		}
		if !slices.Equal(first.trace, second.trace) {
			t.Fatalf("seed %d gave two network traces", seed)
		}
		if slices.Equal(first.trace, previous) {
			t.Fatalf("seeds %d and %d gave the same network trace", seed-1, seed)
		}
		previous = first.trace
	}
}

func TestTimerIgnoresEventsFromBeforeReset(t *testing.T) {
	c := &Cluster{scheduler: NewScheduler()}
	var fired []time.Duration
	timer := runtime{&process{cluster: c}}.AfterFunc(10*time.Millisecond, func() { fired = append(fired, c.Now()) })
	c.scheduler.After(5*time.Millisecond, func() { timer.Reset(10 * time.Millisecond) })
	c.scheduler.After(20*time.Millisecond, func() {
		timer.Reset(time.Millisecond)
		timer.Stop()
	})
	c.scheduler.Run()

	if want := []time.Duration{15 * time.Millisecond}; !slices.Equal(fired, want) {
		t.Fatalf("timer fired at %v, want %v", fired, want)
	}
}

// Followers decide whether their leader is alive by the clock (the disruption
// check in RequestVote). Were that clock real, elections would still succeed
// here, only later, so check the clock itself.
func TestNodesReadTheVirtualClock(t *testing.T) {
	c := NewCluster(1, threeNodes)
	defer c.Close()
	// The error is ignored: this test is not about the elections.
	_, _ = c.RunUntil(time.Second, func() bool { return false })

	for id, node := range c.nodes {
		last := node.GetRaftState().GetLastHeartbeat().Sub(time.Unix(0, 0))
		if last <= 0 || last > time.Second {
			t.Errorf("node %s last reset its election timer at %v, want within (0, 1s]", id, last)
		}
	}
}
