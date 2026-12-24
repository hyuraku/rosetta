package sim

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"rosetta/raft"
)

// commandsAppliedBy returns what a node has applied since it last started, in
// order.
func commandsAppliedBy(c *Cluster, node string) []string {
	var commands []string
	for _, a := range c.applied {
		if a.Node == node && a.Run == c.nodes[node].run {
			commands = append(commands, a.Command)
		}
	}
	return commands
}

// writeUntilCommitted offers command to whoever leads among nodes, again after
// every change of leader, until one of them applies it.
func writeUntilCommitted(t *testing.T, c *Cluster, command string, nodes []string) {
	t.Helper()
	lastTerm := 0
	mustReach(t, c, "commit of "+command, 10*time.Second, func() bool {
		for _, id := range nodes {
			if slices.Contains(commandsAppliedBy(c, id), command) {
				return true
			}
			if term, isLeader := c.nodes[id].GetState(); isLeader && term > lastTerm {
				if _, _, accepted := c.Propose(id, command); accepted {
					lastTerm = term
				}
			}
		}
		return false
	})
}

// partition isolates a leader holding a write it cannot commit, lets the
// majority move on, then heals the network. RunUntil checks the apply histories
// after every event.
func partition(t *testing.T, seed uint64) []Applied {
	t.Helper()
	c := NewCluster(seed, threeNodes)
	defer c.Close()

	committed := []string{"before"}
	writeUntilCommitted(t, c, "before", c.nodeIDs)

	var old string
	mustReach(t, c, "leader", 10*time.Second, func() bool {
		i := slices.IndexFunc(c.nodeIDs, func(id string) bool { return c.nodes[id].IsLeader() })
		if i >= 0 {
			old = c.nodeIDs[i]
		}
		return i >= 0
	})
	c.Isolate(old)
	if _, _, accepted := c.Propose(old, "lost"); !accepted {
		t.Fatalf("seed %d: leader %s refused a write", seed, old)
	}
	majority := slices.DeleteFunc(slices.Clone(c.nodeIDs), func(id string) bool { return id == old })
	for i := range 3 {
		command := fmt.Sprintf("during-%d", i)
		writeUntilCommitted(t, c, command, majority)
		committed = append(committed, command)
	}

	// No new faults or writes from here on: the cluster has to converge.
	c.Heal()
	mustReach(t, c, "convergence", 2*time.Second, func() bool {
		want := commandsAppliedBy(c, c.nodeIDs[0])
		for _, id := range c.nodeIDs {
			got := commandsAppliedBy(c, id)
			if !slices.Equal(got, want) {
				return false
			}
			for _, command := range committed {
				if !slices.Contains(got, command) {
					return false
				}
			}
		}
		return true
	})
	if slices.Contains(commandsAppliedBy(c, old), "lost") {
		t.Fatalf("seed %d: a write only the isolated leader had was applied", seed)
	}
	next := make(map[string]int)
	for _, a := range c.applied {
		next[a.Node]++
		if a.Index != next[a.Node] {
			t.Fatalf("seed %d: %s applied index %d, want %d", seed, a.Node, a.Index, next[a.Node])
		}
	}
	return c.Applied()
}

// The completion criterion of Step 4 in
// docs/deterministic-simulation-testing-plan.md.
func TestPartitionedClusterConvergesAfterHealing(t *testing.T) {
	t.Parallel()
	for seed := range uint64(200) {
		partition(t, seed)
	}
}

func TestPartitionReplaysFromItsSeed(t *testing.T) {
	t.Parallel()
	for seed := range uint64(20) {
		if first, second := partition(t, seed), partition(t, seed); !slices.Equal(first, second) {
			t.Fatalf("seed %d applied %v, then %v", seed, first, second)
		}
	}
}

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
	writeUntilCommitted(t, c, "ready", c.nodeIDs)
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
