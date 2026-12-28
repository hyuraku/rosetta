package sim

import (
	"fmt"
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
