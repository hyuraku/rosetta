package sim

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"

	"rosetta/raft"
)

var (
	errCrashed    = errors.New("sim: the node has crashed")
	errDiskFailed = errors.New("sim: injected disk failure")
)

// process is one run of a node, from a start to a crash. What outlives a crash
// is the disk (and the RNG, so that a restart does not repeat old timeouts).
//
// A crash can hit in the middle of a handler, whose goroutine cannot be stopped
// there. It runs on instead, cut off from everything outside: a dead process
// sends nothing, saves nothing, applies nothing, and its timers never fire.
// Nobody can tell that from a process that stopped at the crash.
type process struct {
	*raft.RaftNode
	cluster *Cluster
	id      string
	run     int
	rng     *rand.Rand
	disk    *disk
	applyCh chan raft.ApplyMsg
	dead    bool
}

func (c *Cluster) startProcess(id string, run int, rng *rand.Rand, d *disk) *process {
	p := &process{
		cluster: c, id: id, run: run, rng: rng, disk: d,
		applyCh: make(chan raft.ApplyMsg, applyBuffer),
	}
	node, err := raft.NewRaftNodeWithPersister(id, c.voters, transport{p}, p.applyCh, p,
		raft.WithTiming(c.timing), raft.WithRuntime(runtime{p}))
	if err != nil {
		panic(fmt.Sprintf("sim: start node %q: %v", id, err))
	}
	p.RaftNode = node
	return p
}

// Crash stops a node between two events, losing all but its disk.
func (c *Cluster) Crash(id string) { c.nodes[id].crash("") }

func (p *process) crash(when string) {
	p.dead = true
	p.cluster.note(p.id + " crashed" + when)
}

// Restart starts a crashed node again from its disk.
func (c *Cluster) Restart(id string) {
	old := c.nodes[id]
	if !old.dead {
		panic(fmt.Sprintf("sim: node %q is still running", id))
	}
	c.note(id + " restarted")
	old.disk.fault = nil
	c.crashed = append(c.crashed, old)
	c.nodes[id] = c.startProcess(id, old.run+1, old.rng, old.disk)
}

// stopped reports whether the process must have no further effect.
func (p *process) stopped() bool { return p.dead || p.cluster.closing }

// GetState hides the last state of a dead process, which nobody can ask for.
func (p *process) GetState() (term int, isLeader bool) {
	if p.dead {
		return 0, false
	}
	return p.RaftNode.GetState()
}

// IsLeader reports whether a live process believes it is the leader.
func (p *process) IsLeader() bool {
	_, isLeader := p.GetState()
	return isLeader
}

// disk holds what one node has saved. A save is atomic: it happens or it does
// not. Partial writes are not simulated.
type disk struct {
	raftState []byte // JSON, as in persistence.FileStorage; nil before any save
	fault     *saveFault
}

// SaveOutcome is what a fault does to a save.
type SaveOutcome int

const (
	// CrashBeforeSave stops the node with the previous state on disk.
	CrashBeforeSave SaveOutcome = iota
	// CrashAfterSave stops the node with the new state on disk, before it can
	// act on that.
	CrashAfterSave
	// FailSave reports an error to the node, which keeps running with the
	// previous state on disk.
	FailSave
)

type saveFault struct {
	outcome SaveOutcome
	matches func(state *raft.PersistentState) bool
	lasting bool
}

// FaultNextSave applies outcome to the node's next save for which matches
// reports true, once. A nil matches means any save. It replaces an earlier fault
// that has not struck yet.
func (c *Cluster) FaultNextSave(id string, outcome SaveOutcome, matches func(state *raft.PersistentState) bool) {
	c.nodes[id].disk.fault = &saveFault{outcome: outcome, matches: matches}
}

// FailSaves fails every save of the node for which matches reports true, until
// RepairDisk or a restart. A nil matches means any save.
func (c *Cluster) FailSaves(id string, matches func(state *raft.PersistentState) bool) {
	c.nodes[id].disk.fault = &saveFault{outcome: FailSave, matches: matches, lasting: true}
}

// RepairDisk removes the node's disk fault, if it has one.
func (c *Cluster) RepairDisk(id string) { c.nodes[id].disk.fault = nil }

// SaveRaftState implements raft.Persister.
func (p *process) SaveRaftState(state *raft.PersistentState) error {
	if p.dead {
		return errCrashed
	}
	fault := p.disk.fault
	if fault != nil && fault.matches != nil && !fault.matches(state) {
		fault = nil
	}
	if fault != nil {
		if !fault.lasting {
			p.disk.fault = nil
		}
		switch fault.outcome {
		case FailSave:
			p.cluster.note(p.id + " failed to save")
			return errDiskFailed
		case CrashBeforeSave:
			p.crash(" before a save")
			return errCrashed
		case CrashAfterSave:
			p.crash(" after a save")
		}
	}
	if p.cluster.loseSaves {
		return nil
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	p.disk.raftState = data
	return nil
}

// LoadRaftState implements raft.Persister.
func (p *process) LoadRaftState() (*raft.PersistentState, error) {
	return p.disk.load()
}

func (d *disk) load() (*raft.PersistentState, error) {
	if d.raftState == nil {
		return nil, nil // as FileStorage does for a node that never saved
	}
	state := &raft.PersistentState{}
	if err := json.Unmarshal(d.raftState, state); err != nil {
		return nil, err
	}
	return state, nil
}
