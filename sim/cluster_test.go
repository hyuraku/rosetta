package sim

import (
	"flag"
	"io"
	"log"
	"os"
	"slices"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	flag.Parse()
	log.SetOutput(io.Discard) // raft logs every RPC
	os.Exit(m.Run())
}

// mustReach is Cluster.Reach for tests that have no use for the error.
func mustReach(t *testing.T, c *Cluster, what string, limit time.Duration, done func() bool) {
	t.Helper()
	must(t, c.Reach(what, limit, done))
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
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
