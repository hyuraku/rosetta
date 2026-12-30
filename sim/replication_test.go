package sim

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"rosetta/raft"
)

// KNOWN_ISSUES.md R22: a healthy learner is promoted even if every one of its
// replies finds a newer entry in the leader's log. A single voter commits its own
// writes at once, so there the commit index is always out of the learner's reach
// as well.
func TestLearnerIsPromotedUnderWrites(t *testing.T) {
	for _, voters := range [][]string{{"A"}, {"A", "B", "C"}} {
		t.Run(fmt.Sprintf("%d voters", len(voters)), func(t *testing.T) {
			c := NewCluster(1, &ClusterConfig{
				NodeIDs: voters,
				Joining: []string{"D"},
				Network: NetworkConfig{MinDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond},
			})
			defer c.Close()
			must(t, writeUntilCommitted(c, "ready", c.nodeIDs))
			leader := c.elections[len(c.elections)-1].Node
			if _, err := c.nodes[leader].ProposeConfigChange(true, "D", "D"); err != nil {
				t.Fatal(err)
			}

			writes := 0
			c.beforeReply = func(from, to string, reply any) {
				if _, ok := reply.(*raft.AppendEntriesReply); !ok || from != "D" || to != leader {
					return
				}
				writes++
				if _, _, accepted := c.Propose(leader, fmt.Sprintf("write-%d", writes)); !accepted {
					t.Fatalf("leader %s refused write %d", leader, writes)
				}
			}
			mustReach(t, c, "promotion", time.Second, func() bool {
				cfg := c.nodes[leader].GetClusterConfig()
				return cfg.IsVoter("D") && !cfg.IsJoint()
			})
			if writes == 0 {
				t.Fatal("nothing was written before the promotion, so this shows nothing")
			}
		})
	}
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
