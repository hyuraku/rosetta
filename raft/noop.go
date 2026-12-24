package raft

// NoOpCommand is the sentinel Command carried by the no-op log entry that a
// newly elected leader appends to its own log. Committing an entry from the
// current term serves two purposes:
//
//   - Figure 8 / §5.4.2: a leader may not consider an entry from a previous term
//     committed merely because it is stored on a majority. Committing a
//     current-term entry (this no-op) lets the commit index safely advance over
//     those inherited entries via the Log Matching Property.
//   - §6.4 (ReadIndex): a linearizable read may only start once the leader has
//     committed at least one entry in its current term, so that its commit index
//     is known to reflect all previously committed entries. The no-op guarantees
//     this precondition is reached shortly after every election.
//
// State machines must recognize this value, advance their applied index over it,
// and otherwise skip it — the no-op mutates no state.
const NoOpCommand = "__raft_noop__"

// entryTypeNoOp labels the no-op entry's LogEntry.Type for observability only.
// The state machine keys off the Command value (NoOpCommand), not this Type,
// because ApplyMsg does not carry the entry's Type field.
const entryTypeNoOp = "noop"

// becomeLeader promotes this node from Candidate to Leader. Callers must hold
// rs.mu. It appends a current-term no-op (see NoOpCommand), initializes the
// leader's per-peer replication state, and stops the election timer. The no-op
// is appended before initializeLeaderState so the peers' NextIndex accounts for
// it and normal replication carries it to followers.
func (rs *RaftState) becomeLeader() {
	rs.state = Leader
	rs.currentLeader = rs.nodeID
	rs.appendNoOpLocked()
	rs.initializeLeaderState()
	rs.electionTimer.Stop()
}

// appendNoOpLocked appends a no-op entry for the current term. Callers must hold
// rs.mu. The entry is persisted like any other log entry so it survives a crash.
//
// If the entry cannot be persisted the append is rolled back rather than kept:
// an in-memory-only no-op could be committed on the strength of this leader's
// own log and then vanish on restart, and it would let a ReadIndex query serve
// state that is not durably committed. Losing the no-op is safe — reads keep
// failing with ErrNoCurrentTermCommit until some current-term entry commits, and
// leadership itself does not depend on it — so the failure is logged,
// becomeLeader continues, and retryNoOpLocked tries again on the next tick.
func (rs *RaftState) appendNoOpLocked() {
	index := rs.lastAbsLogIndex() + 1
	if _, err := rs.appendEntryLocked(NoOpCommand, entryTypeNoOp); err != nil {
		rs.logger.Printf("appendNoOp: persist failed, rolled back no-op at index %d; "+
			"reads stay unavailable until a current-term entry commits: %v", index, err)
	}
}

// retryNoOpLocked appends the no-op that becomeLeader failed to persist.
// Callers must hold rs.mu and be the leader. Without it nothing would commit
// until a client happened to write (KNOWN_ISSUES.md R27).
//
// Terms never decrease along the log, so a last entry of an older term means the
// log holds no entry of the current one. Any current-term entry does the no-op's
// job, a client command included, and none is added then.
//
// It runs on every tick, so a failure is not logged: appendNoOpLocked has already
// reported the first one, and a broken disk would repeat it 20 times a second.
func (rs *RaftState) retryNoOpLocked() {
	if rs.lastAbsLogTerm() == rs.persistent.CurrentTerm {
		return
	}
	if index, err := rs.appendEntryLocked(NoOpCommand, entryTypeNoOp); err == nil {
		rs.logger.Printf("retryNoOp: persisted the no-op at index %d after an earlier failure", index)
	}
}
