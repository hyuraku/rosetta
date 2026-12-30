package sim

import (
	"slices"
	"testing"
	"time"

	"rosetta/raft"
)

// savedSnapshot is a raft.Snapshotter for a leader that already has a snapshot.
type savedSnapshot struct{ raft.SnapshotData }

func (s *savedSnapshot) ReadSnapshot() (*raft.SnapshotData, error) { return &s.SnapshotData, nil }
func (s *savedSnapshot) CreateSnapshot(int, int) ([]byte, error)   { return s.Data, nil }
func (s *savedSnapshot) InstallSnapshot([]byte, int, int) error    { return nil }

// KNOWN_ISSUES.md R24: a follower must keep hearing from its leader while a
// snapshot is on its way, however long one chunk takes. Otherwise it campaigns,
// the leader steps down, and the transfer never finishes.
func TestFollowerDoesNotCampaignDuringASlowSnapshot(t *testing.T) {
	// Several election timeouts, and just below what the leader waits for one
	// chunk: no transfer it still believes in may be dropped as stalled
	// (KNOWN_ISSUES.md R25).
	for _, chunkDelay := range []time.Duration{time.Second, 4900 * time.Millisecond} {
		t.Run(chunkDelay.String(), func(t *testing.T) { transferSlowly(t, chunkDelay) })
	}
}

func transferSlowly(t *testing.T, chunkDelay time.Duration) {
	c := NewCluster(1, &ClusterConfig{
		NodeIDs: []string{"A", "B", "C"},
		Network: NetworkConfig{MinDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond},
	})
	defer c.Close()
	must(t, writeUntilCommitted(c, "first", c.nodeIDs))
	leader := c.elections[len(c.elections)-1].Node
	lagging := c.nodeIDs[slices.IndexFunc(c.nodeIDs, func(id string) bool { return id != leader })]

	// The follower misses a write that the leader then compacts away. Wait until
	// nothing carrying that write is on its way to the follower any more.
	c.Crash(lagging)
	must(t, writeUntilCommitted(c, "second", []string{leader}))
	c.Isolate(lagging)
	if _, err := c.RunUntil(100*time.Millisecond, func() bool { return false }); err != nil {
		t.Fatal(err)
	}
	c.Reconnect(lagging)
	state := c.nodes[leader].GetRaftState()
	last, term := c.nodes[leader].GetLogLength(), state.GetCurrentTerm()
	const chunks = 3
	state.SetSnapshotter(&savedSnapshot{raft.SnapshotData{
		LastIncludedIndex: last, LastIncludedTerm: term, Data: make([]byte, chunks*64*1024),
	}})
	must(t, state.TruncateLogTo(last))

	c.network.extraDelay = func(m Message) time.Duration {
		if _, ok := m.Payload.(rpcMessage).body.(*raft.InstallSnapshotArgs); ok {
			return chunkDelay
		}
		return 0
	}
	c.Restart(lagging)
	elected, from := len(c.elections), len(c.network.trace)
	mustReach(t, c, "installed snapshot", (chunks+1)*chunkDelay, func() bool {
		index, _ := c.nodes[lagging].GetRaftState().GetSnapshotMetadata()
		return index == last
	})
	if got := c.nodes[lagging].GetRaftState().GetCurrentTerm(); got != term || len(c.elections) != elected {
		t.Fatalf("%s moved to term %d, want %d; elections: %v", lagging, got, term, c.elections[elected:])
	}

	// Writes made afterwards still arrive.
	index, _, accepted := c.Propose(leader, "third")
	if !accepted {
		t.Fatalf("leader %s refused a write", leader)
	}
	mustReach(t, c, "copy of the next write", time.Second, func() bool {
		entry := c.nodes[lagging].GetRaftState().GetLogEntry(index)
		return entry != nil && entry.Command == "third"
	})
	checkOneRoundPerPeer(t, c.network.trace[from:], lagging)
}

// checkOneRoundPerPeer fails if two RPCs that can move the leader's idea of
// peer's progress were under way at once. An empty AppendEntries sent alongside
// a snapshot cannot. The trace must be free of losses and timeouts.
func checkOneRoundPerPeer(t *testing.T, trace []NetworkEvent, peer string) {
	t.Helper()
	appends, snapshots := 0, 0
	for _, e := range trace {
		if e.Message.To != peer && e.Message.From != peer {
			continue
		}
		m := e.Message.Payload.(rpcMessage)
		var underWay *int
		switch m.body.(type) {
		case *raft.AppendEntriesArgs, *raft.AppendEntriesReply:
			underWay = &appends
		case *raft.InstallSnapshotArgs, *raft.InstallSnapshotReply:
			underWay = &snapshots
		default:
			continue
		}
		switch {
		case e.Kind == Sent && !m.isReply:
			*underWay++
		case e.Kind == Delivered && m.isReply:
			*underWay--
		}
		if appends > 1 || snapshots > 1 {
			t.Fatalf("%d AppendEntries and %d InstallSnapshot under way to %s at %v", appends, snapshots, peer, e.At)
		}
		if args, ok := m.body.(*raft.AppendEntriesArgs); ok && snapshots > 0 && len(args.Entries) > 0 {
			t.Fatalf("entries were under way during a snapshot: %v", e)
		}
	}
}
