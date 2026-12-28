package sim

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"rosetta/raft"
)

// KNOWN_ISSUES.md R22, which is unfixed: a healthy learner is not promoted while
// each of its replies finds a newer entry in the leader's log. This pins down
// the current behavior; fixing R22 should turn the first half around.
func TestLearnerPromotionStarvesUnderWrites(t *testing.T) {
	c := NewCluster(1, &ClusterConfig{
		NodeIDs: []string{"A", "B", "C"},
		Joining: []string{"D"},
		Network: NetworkConfig{MinDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond},
	})
	defer c.Close()
	must(t, writeUntilCommitted(c, "ready", c.nodeIDs))
	leader := c.elections[len(c.elections)-1].Node
	if _, err := c.nodes[leader].ProposeConfigChange(true, "D", "D"); err != nil {
		t.Fatal(err)
	}
	promoted := func() bool { return c.nodes[leader].GetClusterConfig().IsVoter("D") }

	writes := 0
	c.beforeReply = func(from, to string, reply any) {
		if _, ok := reply.(*raft.AppendEntriesReply); !ok || from != "D" || to != leader {
			return
		}
		writes++
		index, _, accepted := c.Propose(leader, fmt.Sprintf("write-%d", writes))
		if !accepted {
			t.Fatalf("leader %s refused write %d", leader, writes)
		}
		if writes%10 == 0 {
			match := c.nodes[leader].GetRaftState().GetLeaderState().MatchIndex["D"]
			t.Logf("%v: write %d at index %d; D was known to have %d", c.Now(), writes, index, match)
		}
	}
	early, err := c.RunUntil(3*time.Second, promoted)
	if err != nil {
		t.Fatal(err)
	}
	if early {
		t.Fatalf("D was promoted at %v after %d writes; is R22 fixed?", c.Now(), writes)
	}
	if writes < 10 {
		t.Fatalf("only %d writes in 3s, too few to show anything", writes)
	}

	c.beforeReply = nil
	stopped := c.Now()
	mustReach(t, c, "promotion", time.Second, promoted)
	t.Logf("writes stopped at %v; D became a voter %v later", stopped, c.Now()-stopped)
}

// KNOWN_ISSUES.md R26: a follower that fails to save a new term says nothing
// about its log, so the leader must not conclude that it has to start over.
func TestFailedTermSaveDoesNotResendTheLog(t *testing.T) {
	c := NewCluster(1, &ClusterConfig{
		NodeIDs: []string{"A", "B", "C"},
		Network: NetworkConfig{MinDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond},
	})
	defer c.Close()
	const writes = 20
	for i := range writes {
		must(t, writeUntilCommitted(c, fmt.Sprintf("write-%d", i), c.nodeIDs))
	}
	must(t, converge(c, writes))

	// A follower sleeps through an election, so that it learns of the new term
	// from an AppendEntries.
	old := c.elections[len(c.elections)-1].Node
	sleeper := c.nodeIDs[slices.IndexFunc(c.nodeIDs, func(id string) bool { return id != old })]
	c.Crash(sleeper)
	c.Crash(old)
	c.Restart(old)
	elected := len(c.elections)
	mustReach(t, c, "new leader", 10*time.Second, func() bool { return len(c.elections) > elected })

	c.Restart(sleeper)
	failed := false
	c.FaultNextSave(sleeper, FailSave, func(*raft.PersistentState) bool {
		failed = true
		return true
	})
	from := len(c.network.trace)
	want := c.nodes[c.elections[elected].Node].GetLogLength()
	mustReach(t, c, "recovery of "+sleeper, time.Second, func() bool {
		return c.nodes[sleeper].GetLogLength() == want
	})
	if !failed {
		t.Fatalf("%s never had to save anything, so this shows nothing", sleeper)
	}

	// All it lacks is the new leader's no-op.
	for _, e := range c.network.trace[from:] {
		args, ok := e.Message.Payload.(rpcMessage).body.(*raft.AppendEntriesArgs)
		if ok && e.Kind == Sent && e.Message.To == sleeper && len(args.Entries) > 1 {
			t.Fatalf("the leader sent %d entries to %s, which lacks one", len(args.Entries), sleeper)
		}
	}
}
