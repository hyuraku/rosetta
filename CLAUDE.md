# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

Distributed key-value store implementing the Raft consensus algorithm in Go — a learning project.

**Never describe this project as production-ready in code or docs.** The happy path (leader election, log replication, HTTP KV API, crash recovery) works, but confirmed violations of Raft's safety properties remain. `KNOWN_ISSUES.md` is the live, authoritative status — read it before relying on any behavior.

## Gotchas

Things that will waste your time if you don't know them:

- **`make bench` and `go test -bench` find nothing.** There are no Go `Benchmark*` functions in this repo. Benchmarking is an external HTTP-level tool: `cd examples/benchmark && go build . && ./benchmark -url=http://localhost:9080`. The read workload uses deterministic, index-derived keys shared between preload and reads, so it is expected to hit — see `KNOWN_ISSUES.md` (R18, fixed).
- **Compaction's known safety and liveness defects on the receive path are fixed.** Group A is clear (A7, the InstallSnapshot receiver keeping a divergent suffix, is fixed in `019d33e`), and so are the three snapshot-path issues the 2026-09-06 re-audit found (`docs/raft-audit-2026-09-06.md`): cross-file generation consistency (R3, `0695b95`), metadata/payload sampled from different generations (R4, `f53617e`), and an older snapshot rolling back applied state (R5, `156510a`). The liveness gap (B3, `f873d9b`) is closed too — the handler still writes the payload under `rs.mu`, but the `applyCh` hand-off is queued for the applier instead of blocking the lock holder. Note `MaxRaftState=0` is not settable — `Validate` rejects it (`config/config.go`), despite older docs suggesting it as a workaround.
- **Election/heartbeat timing is configurable, but only through `-config`.** `config.Config`'s `ElectionTimeout`/`HeartbeatTimeout` are wired into `raft.Timing` via the functional option `raft.WithTiming` (`main.go`'s `resolveConfig` path); there are no `-election-timeout`/`-heartbeat-timeout` flags. `ElectionTimeout` is the timeout base, and the jitter added on top is the same length again ([base, 2*base) — 150-300ms at the defaults). `SnapshotInterval` and `LogLevel` remain reserved: declared in the config struct, read by nothing (`KNOWN_ISSUES.md` R16, fixed for the timing fields; these two are explicitly still unread).
- **`RaftNode.Kill` is synchronous and must stay that way.** It joins every goroutine the node started, so the caller can close `applyCh` right after it (`kvs.Close()`) without racing an in-flight apply — the `send on closed channel` of `KNOWN_ISSUES.md` R19. Anything inside `raft/` that needs a goroutine must start it with `rs.spawn` (`raft/state.go`); a bare `go` statement is invisible to shutdown, and a spawn refused because Stop has begun leaves any slot the caller reserved for it to release.
- **Inside `raft/`, take time, randomness, timers and RPC deadlines from the helpers in `raft/runtime.go`** (`rs.now`, `rs.int63n`, `rs.withTimeout`, …), never from `time`, `math/rand` or `context` directly. The simulator in `sim/` replaces them, and one direct call silently makes a seed stop reproducing. A simulated node does not run `RaftNode.run` or `applier`; timers call the same handlers, so new work belongs in a handler, not in those loops.
- **Reads fail immediately after an election, on purpose.** A newly elected leader appends a current-term no-op; until that commits, reads return `ErrNoCurrentTermCommit`. This is correct ReadIndex behavior, not a bug to fix.
- **Writes only go to the leader.** PUT/DELETE against a follower return HTTP 503 with redirect information. Tests that hit an arbitrary node will flake. `POST /cluster/add` and `/cluster/remove` behave the same way; `GET /cluster/config` is answered by any node.
- **`-join` is still rejected** even though membership changes exist. A server is added by starting it with the *existing* cluster's `-peers` list — so it is not a voter yet and will not campaign — and then POSTing to the leader's `/cluster/add`. `network/discovery.go`'s `ClusterManager` is not on that path at all.
- **`/cluster/add` adds a learner, not a voter.** The append is a single, non-joint configuration that leaves `Voters` alone and puts the server in `Learners`; it is replicated to but no quorum counts it (`QuorumReached` is unchanged by design). The leader promotes it itself — `promoteCaughtUpLearnerLocked`, called under `rs.mu` right after `MatchIndex` moves — and only then is there a C_old,new. So a test that adds a server must poll for it in `voters`, not just for the call to return. While a learner exists the addition is in flight: every other change returns `ErrConfigChangeInProgress`, except removing that learner. Permanent learners / read replicas are out of scope (`KNOWN_ISSUES.md` R20, fixed).
- **A `RequestVote` from a node that has a live leader is ignored, term and all** (§6). If a test needs a vote granted right after an AppendEntries, ask within the current term — a higher term is deliberately disregarded for one election timeout.
- **Every path that ends up a follower must go through `becomeFollowerLocked` (`raft/state.go`)**, which adopts the term, clears the leader state, re-arms the election timer and persists. Rolling your own transition is how R6 happened: a demoted leader kept the stopped timer and never campaigned again. Inside `raft/`, reset the timer with `resetElectionTimerLocked` (requires `rs.mu`); the exported `ResetElectionTimer` takes the lock itself, so calling it under `rs.mu` deadlocks.
- **Use `raft.NewMockTransport()` in tests**, not the HTTP transport — deterministic in-memory RPC, no network timing.

## Architectural Invariants

Package layout is visible from `ls`; these design decisions are not.

- **`applyCh` is the only bridge** between the Raft layer and the KV state machine. Commands are applied in order after majority commit — nothing bypasses it. Since B3 (`f873d9b`) there is also exactly one writer: the applier goroutine (`raft/applier.go`). Consensus paths only advance `CommitIndex` (or queue a snapshot) and call `notifyApplierLocked`; the applier claims the work under `rs.mu`, copies it out, and sends with no lock held. `LastApplied` therefore means "claimed by the applier", not "in the state machine" — advancing it under the lock is what makes `InstallSnapshot`'s monotonicity guard order the snapshot ahead of every command above its index.
- **Reads use the ReadIndex protocol** (Raft dissertation §6.4), not leases: the leader captures its commit index, confirms leadership with a fresh heartbeat quorum, waits until the state machine has applied through that index, then serves from local state without appending to the log. This replaced lease-based reads and closed the D1–D3 linearizability gaps.
- **Persistence is atomic write-then-rename**, to `<data-dir>/<node-id>/raft_state.json` and `.../snapshot.json`, but only per file. The `Storage` interface (`persistence/interface.go`) exists so tests can inject storage; `FileStorage` is its on-disk implementation.
- **There is still no cross-file atomicity, so ordering carries the guarantee instead** (R3, `0695b95`). The InstallSnapshot receiver makes the KV payload durable, then the Raft boundary, then updates memory — in that order, so a crash can only leave the snapshot *ahead* of the Raft state. Startup enforces the rule: `persistence.VerifySnapshotConsistency` refuses to boot when the Raft boundary is ahead of the snapshot, and the KV apply loop ignores replayed entries at or below its `lastAppliedIndex` to absorb the other direction. Preserve that ordering in any change to the receive path. The applier split (B3) kept it: the handler still makes the payload durable and then the boundary, under one `rs.mu` acquisition, before the snapshot is queued for the applier — only the third step became asynchronous.
- **The cluster configuration is decided by log entries and takes effect the moment one is received**, committed or not (paper §6, KNOWN_ISSUES.md R14). It lives in `PersistentState.Config` and is re-derived from the log on every change, which is what makes a truncated configuration entry revert to the previous one; `SnapshotConfig` holds the configuration at the snapshot boundary for when compaction has removed every entry, and an `InstallSnapshot` carries it. Nothing decides a quorum from the `-peers` list — `ClusterConfig.QuorumReached` does, requiring a majority of both the old and the new voter set while the configuration is joint.
- **Pending KV operations carry unique IDs** (`opID`, `kvstore/store.go:583`) so client requests can be matched against applied commands across timeouts and leadership changes. Since R9 (`29bf047`) the ID is registered in `pendingOps` *before* `raft.Start` is called, not after: a commit that reaches `applyLoop` racing ahead of the registration would otherwise find nothing to deliver its result to. If `Start` reports the node is no longer leader, or the append could not be made durable, the registration is removed immediately so a failed `Start` cannot leak a `pendingOps` entry.

## Documentation Discipline

The docs previously drifted badly out of sync with the code (three contradictory "generations" coexisted until the 2026-07 overhaul). To prevent a recurrence:

- **Same-PR rule**: any PR that changes behavior in `raft/`, `kvstore/`, `network/`, `persistence/`, or `main.go` MUST update the affected docs and `KNOWN_ISSUES.md` in the same PR (including marking fixed issues as fixed, with the commit hash)
- **Verification headers**: each file under `docs/` carries a `Last verified: <date> against commit <hash>` line below its title. Update it when you verify or update a doc against the code
- **No aspirational docs**: document what the code does now. Planned or partially wired features must be labeled as such, with a `KNOWN_ISSUES.md` reference where one exists
- `docs/safety-review-2026-07-07.md` is a **frozen** point-in-time report — never edit it; record status changes in `KNOWN_ISSUES.md` instead
- **This file is subject to the same rule.** Do not mirror file listings, Makefile targets, or API endpoints here — they belong to `ls`, `make help`, and `docs/api.md`, and a copy will silently rot.

## Where to Look

- `make help` — build, test, lint, and run targets
- `docs/README.md` — documentation index (API reference, persistence, log compaction, Raft paper compliance, codebase walkthrough)
- `KNOWN_ISSUES.md` — live safety-issue status; `TODO.md` — feature roadmap
- `examples/simple-cluster/` — `start.sh` / `demo.sh` / `stop.sh` for a local 3-node cluster
