package sim

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"time"

	"rosetta/raft"
)

// The first half of the completion criterion of Step 5 in
// docs/deterministic-simulation-testing-plan.md: a crash just before a save
// loses it, and a crash just after keeps it.
func TestRestartRecoversTheLastCompletedSave(t *testing.T) {
	for _, tt := range []struct {
		name    string
		outcome SaveOutcome
		voted   bool
	}{
		{"crash before the save", CrashBeforeSave, false},
		{"crash after the save", CrashAfterSave, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for seed := range uint64(50) {
				c := NewCluster(seed, threeNodes)
				t.Cleanup(c.Close)

				// Strike when A saves a vote for someone else. The save before it
				// was of the same term without a vote.
				var before, attempted *raft.PersistentState
				c.FaultNextSave("A", tt.outcome, func(state *raft.PersistentState) bool {
					if state.VotedFor == nil || *state.VotedFor == "A" {
						return false
					}
					before, _ = c.nodes["A"].disk.load()
					attempted = &raft.PersistentState{CurrentTerm: state.CurrentTerm, VotedFor: state.VotedFor}
					return true
				})
				ok, err := c.RunUntil(5*time.Second, func() bool { return c.nodes["A"].dead })
				if err != nil {
					t.Fatal(err)
				}
				if !ok {
					continue // A led all along and never voted for another node
				}
				if before == nil || before.VotedFor != nil || before.CurrentTerm != attempted.CurrentTerm {
					t.Fatalf("seed %d: unexpected save before the vote: %+v", seed, before)
				}

				c.Restart("A")
				want := before
				if tt.voted {
					want = attempted
				}
				state := c.nodes["A"].GetRaftState()
				if state.GetCurrentTerm() != want.CurrentTerm || !reflect.DeepEqual(state.GetVotedFor(), want.VotedFor) {
					t.Fatalf("seed %d: recovered term %d, vote %v, want term %d, vote %v", seed,
						state.GetCurrentTerm(), state.GetVotedFor(), want.CurrentTerm, want.VotedFor)
				}
				return
			}
			t.Fatal("A never voted for another node")
		})
	}
}

// The second half: a node that answered a vote request keeps to its vote after a
// restart.
func TestRestartedNodeDoesNotVoteTwice(t *testing.T) {
	for seed := range uint64(50) {
		c := NewCluster(seed, threeNodes)
		t.Cleanup(c.Close)
		mustReach(t, c, "leader", 10*time.Second, func() bool { return len(c.elections) > 0 })

		won := c.elections[0]
		i := slices.IndexFunc(c.nodeIDs, func(id string) bool {
			state := c.nodes[id].GetRaftState()
			vote := state.GetVotedFor()
			return id != won.Node && state.GetCurrentTerm() == won.Term && vote != nil && *vote == won.Node
		})
		if i < 0 {
			t.Fatalf("seed %d: %s won term %d without a vote", seed, won.Node, won.Term)
		}
		voter := c.nodeIDs[i]
		c.Crash(voter)
		c.Restart(voter)

		ask := func(candidate string) bool {
			// A log as good as any, so that only the earlier vote can matter.
			args := &raft.RequestVoteArgs{Term: won.Term, CandidateID: candidate, LastLogIndex: 100, LastLogTerm: won.Term}
			reply := &raft.RequestVoteReply{}
			if err := c.nodes[voter].RequestVote(args, reply); err != nil {
				t.Fatal(err)
			}
			return reply.VoteGranted
		}
		if ask("someone else") {
			t.Fatalf("seed %d: %s voted twice in term %d", seed, voter, won.Term)
		}
		if !ask(won.Node) {
			t.Fatalf("seed %d: %s refused to repeat its vote, so the refusal above proves nothing", seed, voter)
		}
	}
}

func TestCrashedNodeIsSilent(t *testing.T) {
	c := NewCluster(1, threeNodes)
	defer c.Close()
	mustReach(t, c, "leader", 10*time.Second, func() bool { return len(c.elections) > 0 })
	leader := c.elections[0].Node
	// Let it send heartbeats, so that replies and timeouts are outstanding.
	if _, err := c.RunUntil(100*time.Millisecond, func() bool { return false }); err != nil {
		t.Fatal(err)
	}

	c.Crash(leader)
	before := len(c.network.trace)
	saved := slices.Clone(c.nodes[leader].disk.raftState)
	mustReach(t, c, "new leader", 10*time.Second, func() bool { return len(c.elections) > 1 })
	for _, e := range c.network.trace[before:] {
		if e.Kind == Sent && e.Message.From == leader {
			t.Fatalf("crashed node sent a message: %v", e)
		}
	}
	if !slices.Equal(saved, c.nodes[leader].disk.raftState) {
		t.Fatal("crashed node wrote to its disk")
	}
}

// A vote that could not be saved must not be given: after a crash the node would
// not remember it.
func TestVoteIsRefusedWhenItCannotBeSaved(t *testing.T) {
	c := NewCluster(1, threeNodes)
	defer c.Close()
	c.FaultNextSave("A", FailSave, func(state *raft.PersistentState) bool { return state.VotedFor != nil })
	ask := func() bool {
		reply := &raft.RequestVoteReply{}
		if err := c.nodes["A"].RequestVote(&raft.RequestVoteArgs{Term: 1, CandidateID: "B"}, reply); err != nil {
			t.Fatal(err)
		}
		return reply.VoteGranted
	}
	if ask() {
		t.Fatal("A gave a vote it failed to save")
	}
	if !ask() {
		t.Fatal("A refused the same vote with a working disk, so the refusal above proves nothing")
	}
}

func endsWithNoOp(state *raft.PersistentState) bool {
	return len(state.Log) > 0 && state.Log[len(state.Log)-1].Command == raft.NoOpCommand
}

// KNOWN_ISSUES.md R27, which is unfixed: a leader that fails to save its no-op
// never tries again, so nothing commits until a client writes. This pins down
// the current behavior; fixing R27 should turn the first half around.
func TestLeaderWithoutNoOpCommitsNothingUntilAWrite(t *testing.T) {
	c := NewCluster(1, threeNodes)
	defer c.Close()
	for _, id := range c.nodeIDs {
		c.FaultNextSave(id, FailSave, endsWithNoOp)
	}
	mustReach(t, c, "leader", 10*time.Second, func() bool { return len(c.elections) > 0 })
	leader := c.elections[0]
	c.Heal() // the disk failure was the last fault

	committed, err := c.RunUntil(time.Minute, func() bool { return len(c.applied) > 0 })
	if err != nil {
		t.Fatal(err)
	}
	if committed {
		t.Fatalf("%v was applied without a write; is R27 fixed?", c.applied[0])
	}
	if len(c.elections) != 1 || !c.nodes[leader.Node].IsLeader() {
		t.Fatalf("leadership moved, so this shows nothing: %v", c.elections)
	}

	if _, _, accepted := c.Propose(leader.Node, "write"); !accepted {
		t.Fatalf("leader %s refused a write", leader.Node)
	}
	mustReach(t, c, "commit of the write", time.Second, func() bool {
		return slices.Contains(commandsAppliedBy(c, leader.Node), "write")
	})
}

// Figure 8 of the Raft paper: an entry of an earlier term must not be committed
// by counting its copies (§5.4.2), because a leader without it can still win.
//
// Rosetta's leaders append a no-op on election and always replicate up to the
// end of the log, so an old entry never reaches a majority without a current one
// alongside. The rule matters only if saving that no-op fails.
func TestOldTermEntryIsNotCommittedByCounting(t *testing.T) {
	t.Parallel()
	for seed := range uint64(100) {
		c := NewCluster(seed, threeNodes)
		t.Cleanup(c.Close)
		reach := func(what string, done func() bool) {
			t.Helper()
			mustReach(t, c, what, 10*time.Second, done)
		}

		writeUntilCommitted(t, c, "base", c.nodeIDs)
		reach("agreement with a leader", func() bool {
			return slices.ContainsFunc(c.nodeIDs, func(id string) bool { return c.nodes[id].IsLeader() }) &&
				!slices.ContainsFunc(c.nodeIDs, func(id string) bool {
					return !slices.Contains(commandsAppliedBy(c, id), "base")
				})
		})

		// 1. The leader takes a write that reaches nobody.
		first := c.nodeIDs[slices.IndexFunc(c.nodeIDs, func(id string) bool { return c.nodes[id].IsLeader() })]
		c.Isolate(first)
		index, _, accepted := c.Propose(first, "old")
		if !accepted {
			t.Fatalf("seed %d: %s refused a write", seed, first)
		}

		// 2. Another node wins, and crashes with its no-op on its own disk only.
		elected := len(c.elections)
		reach("second leader", func() bool { return len(c.elections) > elected })
		second := c.elections[elected].Node
		c.Crash(second)

		// 3. The first leader returns and wins again, having the longer log, but
		// fails to save its no-op. It copies "old" to the third node.
		c.FaultNextSave(first, FailSave, func(state *raft.PersistentState) bool {
			return endsWithNoOp(state) && len(state.Log) > index
		})
		c.Reconnect(first)
		elected = len(c.elections)
		reach("return of the first leader", func() bool { return len(c.elections) > elected })
		if got := c.elections[elected].Node; got != first || c.nodes[first].disk.fault != nil {
			t.Fatalf("seed %d: %s won, want %s with a failed no-op", seed, got, first)
		}
		third := c.nodeIDs[slices.IndexFunc(c.nodeIDs, func(id string) bool { return id != first && id != second })]
		reach("copy of the old write", func() bool {
			entry := c.nodes[third].GetRaftState().GetLogEntry(index)
			return entry != nil && entry.Command == "old"
		})
		if _, err := c.RunUntil(120*time.Millisecond, func() bool { return false }); err != nil {
			t.Fatal(err)
		}

		// 4. The second leader comes back with a newer last term, wins, and
		// overwrites "old". RunUntil fails if anyone had applied it.
		c.Crash(first)
		c.Restart(second)
		elected = len(c.elections)
		reach("return of the second leader", func() bool { return len(c.elections) > elected })
		c.Restart(first)
		c.Heal()
		converge(t, c, index+1)
	}
}

// converge waits until all nodes run and have applied the same entries, at least
// up to index.
func converge(t *testing.T, c *Cluster, index int) {
	t.Helper()
	mustReach(t, c, "convergence", 5*time.Second, func() bool {
		want := commandsAppliedBy(c, c.nodeIDs[0])
		return len(want) >= index && !slices.ContainsFunc(c.nodeIDs, func(id string) bool {
			return !slices.Equal(commandsAppliedBy(c, id), want)
		})
	})
}

// chaos throws random crashes, partitions and writes at a cluster, then stops
// and expects it to recover with every applied entry in place.
func chaos(t *testing.T, seed uint64) (applied []Applied, crashes int) {
	t.Helper()
	c := NewCluster(seed, threeNodes)
	defer c.Close()
	//nolint:gosec // G404: a repeatable RNG is the point
	rng := rand.New(rand.NewPCG(seed, 1<<32)) // a stream no node uses

	for step := range 60 {
		id := c.nodeIDs[rng.IntN(len(c.nodeIDs))]
		switch action := rng.IntN(8); {
		case c.nodes[id].dead:
			c.Restart(id)
			crashes++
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
			c.network.cfg.DropRate = threeNodes.Network.DropRate
		default:
			for _, node := range c.nodeIDs {
				c.Propose(node, fmt.Sprintf("write-%d", step))
			}
		}
		pause := time.Duration(rng.Int64N(int64(300 * time.Millisecond)))
		if _, err := c.RunUntil(pause, func() bool { return false }); err != nil {
			t.Fatal(err)
		}
	}

	c.Heal()
	last := 0
	for _, id := range c.nodeIDs {
		c.nodes[id].disk.fault = nil
		if c.nodes[id].dead {
			c.Restart(id)
			crashes++
		}
	}
	for _, a := range c.applied {
		last = max(last, a.Index)
	}
	// Without a write the cluster might stay as it is: KNOWN_ISSUES.md R27.
	writeUntilCommitted(t, c, "final", c.nodeIDs)
	converge(t, c, last)
	return c.Applied(), crashes
}

func TestChaosKeepsSafetyAndRecovers(t *testing.T) {
	t.Parallel()
	crashes, applied := 0, 0
	for seed := range uint64(200) {
		a, n := chaos(t, seed)
		crashes += n
		applied += len(a)
	}
	t.Logf("%d crashes, %d entries applied", crashes, applied)
}

func TestChaosReplaysFromItsSeed(t *testing.T) {
	t.Parallel()
	for seed := range uint64(10) {
		first, _ := chaos(t, seed)
		second, _ := chaos(t, seed)
		if !slices.Equal(first, second) {
			t.Fatalf("seed %d applied two different histories", seed)
		}
	}
}
