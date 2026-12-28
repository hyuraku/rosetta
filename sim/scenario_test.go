package sim

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"time"
)

var threeNodes = &ClusterConfig{
	NodeIDs: []string{"A", "B", "C"},
	Network: NetworkConfig{
		MinDelay: time.Millisecond,
		MaxDelay: 20 * time.Millisecond,
		DropRate: 0.05,
	},
}

// A scenario drives a new cluster and returns a *Failure if it misbehaves. All
// it does must follow from the cluster's seed.
type scenario func(c *Cluster) error

var scenarios = map[string]scenario{
	"reelection": reelection,
	"partition":  partition,
	"chaos":      chaos,
}

// regressionSeeds have failed before. Any change to a scenario, or to how random
// numbers are drawn, gives a seed a new meaning, so a failure worth keeping also
// needs a test that sets it up step by step.
var regressionSeeds = map[string][]uint64{
	"chaos": {1162}, // KNOWN_ISSUES.md R27: TestLeaderRetriesItsNoOp
}

// runScenario returns the closed cluster, for its histories, and the outcome.
func runScenario(run scenario, seed uint64, cfg *ClusterConfig) (*Cluster, error) {
	c := NewCluster(seed, cfg)
	defer c.Close()
	return c, run(c)
}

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
func writeUntilCommitted(c *Cluster, command string, nodes []string) error {
	lastTerm := 0
	return c.Reach("commit of "+command, 10*time.Second, func() bool {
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

// converge waits until all nodes have applied the same entries, at least up to
// index.
func converge(c *Cluster, index int) error {
	return c.Reach("convergence", 5*time.Second, func() bool {
		want := commandsAppliedBy(c, c.nodeIDs[0])
		return len(want) >= index && !slices.ContainsFunc(c.nodeIDs, func(id string) bool {
			return !slices.Equal(commandsAppliedBy(c, id), want)
		})
	})
}

// reelection elects a leader, isolates it until another node takes over, then
// reconnects it and lets the cluster settle. It is the completion criterion of
// Step 3 in docs/deterministic-simulation-testing-plan.md.
func reelection(c *Cluster) error {
	if err := c.Reach("first leader", 10*time.Second, func() bool { return len(c.elections) > 0 }); err != nil {
		return err
	}
	old := c.elections[0]
	c.Isolate(old.Node)
	if err := c.Reach("second leader", 10*time.Second, func() bool {
		last := c.elections[len(c.elections)-1]
		return last.Node != old.Node && last.Term > old.Term
	}); err != nil {
		return err
	}
	c.Reconnect(old.Node)
	return c.Reach("step down of the old leader", 10*time.Second, func() bool {
		term, isLeader := c.nodes[old.Node].GetState()
		return !isLeader && term > old.Term
	})
}

// partition isolates a leader holding a write it cannot commit, lets the
// majority move on, then heals the network. It is the completion criterion of
// Step 4.
func partition(c *Cluster) error {
	committed := []string{"before"}
	if err := writeUntilCommitted(c, "before", c.nodeIDs); err != nil {
		return err
	}

	var old string
	if err := c.Reach("leader", 10*time.Second, func() bool {
		i := slices.IndexFunc(c.nodeIDs, func(id string) bool { return c.nodes[id].IsLeader() })
		if i >= 0 {
			old = c.nodeIDs[i]
		}
		return i >= 0
	}); err != nil {
		return err
	}
	c.Isolate(old)
	if _, _, accepted := c.Propose(old, "lost"); !accepted {
		return c.fail("leader %s refused a write", old)
	}
	majority := slices.DeleteFunc(slices.Clone(c.nodeIDs), func(id string) bool { return id == old })
	for i := range 3 {
		command := fmt.Sprintf("during-%d", i)
		if err := writeUntilCommitted(c, command, majority); err != nil {
			return err
		}
		committed = append(committed, command)
	}

	// No new faults or writes from here on: the cluster has to converge.
	c.Heal()
	if err := c.Reach("convergence", 2*time.Second, func() bool {
		want := commandsAppliedBy(c, c.nodeIDs[0])
		return !slices.ContainsFunc(c.nodeIDs, func(id string) bool {
			return !slices.Equal(commandsAppliedBy(c, id), want)
		}) && !slices.ContainsFunc(committed, func(command string) bool {
			return !slices.Contains(want, command)
		})
	}); err != nil {
		return err
	}
	if slices.Contains(commandsAppliedBy(c, old), "lost") {
		return c.fail("a write only the isolated leader had was applied")
	}
	next := make(map[string]int)
	for _, a := range c.applied {
		next[a.Node]++
		if a.Index != next[a.Node] {
			return c.fail("%s applied index %d, want %d", a.Node, a.Index, next[a.Node])
		}
	}
	return nil
}

// chaos throws random crashes, disk failures, partitions and writes at a
// cluster, then stops and expects it to recover with every applied entry in
// place.
func chaos(c *Cluster) error {
	rng := rand.New(rand.NewPCG(c.seed, 1<<32)) //nolint:gosec // G404: repeatable on purpose; a stream no node uses
	dropRate := c.network.cfg.DropRate
	for step := range 60 {
		id := c.nodeIDs[rng.IntN(len(c.nodeIDs))]
		switch action := rng.IntN(8); {
		case c.nodes[id].dead:
			c.Restart(id)
		case action == 0:
			c.Crash(id)
		case action == 1:
			c.FaultNextSave(id, CrashBeforeSave, nil)
		case action == 2:
			c.FaultNextSave(id, CrashAfterSave, nil)
		case action == 3:
			c.FaultNextSave(id, FailSave, nil)
		case action == 4:
			c.Isolate(id)
		case action == 5:
			c.Heal()
			c.network.cfg.DropRate = dropRate
		default:
			for _, node := range c.nodeIDs {
				c.Propose(node, fmt.Sprintf("write-%d", step))
			}
		}
		pause := time.Duration(rng.Int64N(int64(300 * time.Millisecond)))
		if _, err := c.RunUntil(pause, func() bool { return false }); err != nil {
			return err
		}
	}

	c.Heal()
	for _, id := range c.nodeIDs {
		c.RepairDisk(id)
		if c.nodes[id].dead {
			c.Restart(id)
		}
	}
	last := 0
	for _, a := range c.applied {
		last = max(last, a.Index)
	}
	// It must recover without the help of a write (KNOWN_ISSUES.md R27), and only
	// then prove that it still takes one.
	if err := converge(c, last); err != nil {
		return err
	}
	return writeUntilCommitted(c, "final", c.nodeIDs)
}
