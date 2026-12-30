# Rosetta - Future Features TODO

This document tracks planned features and enhancements for the Rosetta distributed key-value store.

> **Note:** Bugs and safety violations are NOT tracked here — the authoritative,
> up-to-date list is [KNOWN_ISSUES.md](KNOWN_ISSUES.md). Fixing the confirmed
> safety issues there takes priority over every feature on this page.

## Status Legend
- 🔴 **High Priority** - Critical for correctness or usefulness
- 🟡 **Medium Priority** - Important for usability and functionality
- 🟢 **Low Priority** - Nice to have, enhances user experience
- ✅ **Completed** - Already implemented

---

## Completed Features ✅

- [x] **Persistence (Crash Recovery)** - Implemented in feature/raft-persistence
  - Raft state persistence (term, votedFor, log)
  - KV store snapshot storage
  - Automatic recovery on restart
  - Atomic file writes for data integrity
  - Comprehensive unit and integration tests

---

## High Priority Features 🔴

### 1. Log Compaction / Snapshotting — Rework ✅ Complete
**Priority:** 🔴 High
**Estimated Effort:** Large (2-3 weeks)
**Status:** Done — group A in [KNOWN_ISSUES.md](KNOWN_ISSUES.md) has no open safety issue

**Description:**
The rework is finished. The safety review had found that absolute/relative index
conversion was handled only on the leader's send path, that the snapshotter was
never wired in production, and that the InstallSnapshot receiver kept a divergent
suffix. All of that is fixed; compaction no longer has to be avoided for safety.

**Requirements:** (all met)
- [x] Unify absolute/relative index handling across ALL paths (receive, vote, commit, apply) — `8ad5367`
- [x] Wire `raft.Snapshotter` in production (`main.go`) with a compatible snapshot format — `d0cbdc1`, `c516f54`
- [x] Persist follower-side snapshots received via InstallSnapshot — `c516f54`
- [x] Term check for retained log suffix on InstallSnapshot (paper §7) — `019d33e`
- [x] Restore `LastApplied`/`CommitIndex` from snapshot on restart — `8ad5367`

**Follow-up (not part of this item):**
- B3 in [KNOWN_ISSUES.md](KNOWN_ISSUES.md) is fixed (`f873d9b`) together with
  item 2.5 below: the InstallSnapshot receiver no longer sends to `applyCh` while
  holding `rs.mu`, it queues the snapshot for the applier goroutine. The
  durability ordering inside the handler (payload, then Raft boundary, then the
  hand-off) is unchanged.
- Integration coverage for automatic snapshot creation through the KV store and
  for recovery from a snapshot after restart is still missing
  (`docs/log-compaction.md`, Testing section).
- R3, R4, R5 in [KNOWN_ISSUES.md](KNOWN_ISSUES.md) (2026-09-06 re-audit) are
  fixed (`0695b95` / `f53617e` / `156510a`): the receive path persists the KV
  payload before the Raft boundary and startup refuses an unrecoverable pair;
  the send path ships one immutable (index, term, data) envelope; and both
  receivers refuse a snapshot at or below what they have already applied.
- R19 in [KNOWN_ISSUES.md](KNOWN_ISSUES.md) is fixed (`7c96f14` / `13570d5`),
  alongside B3 as planned: `RaftNode.Kill` joins every goroutine it started
  before returning, and `main.go` stops the HTTP API and the Raft transport
  before killing the node and closing `applyCh`.
- R15 in [KNOWN_ISSUES.md](KNOWN_ISSUES.md) is fixed
  (`c8c87d0` / `3ad0220` / `b3fbdbb`): `InstallSnapshotArgs` carries
  `Offset`/`Done`, the leader ships the payload as 64 KiB chunks, and the
  receiver assembles them without touching its Raft state, the state machine or
  either file until the final chunk. Resumption is deliberately not implemented
  — a failed round restarts from offset 0 with a freshly read envelope. Still
  open from the original "Streaming" idea in `docs/log-compaction.md`: neither
  end's memory is bounded, since the receiver assembles the whole payload before
  installing it in one atomic write.

**Related Files:**
- `raft/snapshot.go` (new)
- `raft/rpc.go` (add InstallSnapshot RPC)
- `kvstore/store.go` (auto-snapshot logic)
- `config/config.go` (add compaction config)

**References:**
- Raft Paper Section 7: Log compaction
- etcd implementation

---

### 2. Monitoring & Observability
**Priority:** 🔴 High
**Estimated Effort:** Medium (1-2 weeks)
**Status:** Not Started

**Description:**
Add comprehensive monitoring and observability features for production operations.

**Requirements:**
- Prometheus metrics endpoint (`/metrics`)
- Health check endpoint (`/health`)
- Structured logging (JSON format)
- OpenTelemetry distributed tracing support
- Key metrics to track:
  - Request latency (p50, p90, p99)
  - Throughput (ops/sec)
  - Leader election count
  - Log size and growth rate
  - Snapshot frequency
  - Node status (leader/follower/candidate)
  - Replication lag

**Implementation Steps:**
1. Add Prometheus client library
2. Implement metrics collection points throughout codebase
3. Create `/metrics` endpoint
4. Add structured logging with configurable levels
5. Implement `/health` endpoint with detailed checks
6. Add OpenTelemetry integration (optional)
7. Create Grafana dashboard examples

**Related Files:**
- `monitoring/metrics.go` (new)
- `monitoring/health.go` (new)
- `monitoring/logging.go` (new)
- `main.go` (add metrics HTTP handler)
- `docs/monitoring.md` (new)

---

### 2.5. Decouple Log Application into a Dedicated Applier Goroutine
**Priority:** 🔴 High
**Estimated Effort:** Medium (3-5 days)
**Status:** ✅ Done (`f873d9b`, with the shutdown half in `7c96f14` / `13570d5`) —
see [KNOWN_ISSUES.md](KNOWN_ISSUES.md) (B3, R19) for the tracked status and the
design notes.

**Background:**
`applyEntries` (`raft/log.go`, since removed) sent committed entries to `applyCh` while holding
`rs.mu`. A prior bug silently dropped entries with a non-blocking `select`/`default`
send while `LastApplied` had already advanced, permanently skipping committed entries
(Raft state-machine safety violation). This was fixed by switching to a blocking send,
which guaranteed safety but kept `rs.mu` held until the state machine drained the
channel. Under heavy write bursts (once `applyCh`'s buffer of 100 filled), the entire
node stalled — vote responses, heartbeat handling, and the election timer were all
blocked — trading liveness for safety.

**Goal:**
Separate application from consensus. A dedicated applier goroutine should wait for
`CommitIndex` to advance (via a condition variable or a notify channel) and send to
`applyCh` **without holding `rs.mu`**, so consensus progress is never blocked by a slow
state machine. This is the standard MIT 6.824-style pattern.

**Requirements:** (all met)
- [x] Applier goroutine reads `CommitIndex`/`LastApplied` and copies entries under a
  brief lock, then releases `rs.mu` before sending to `applyCh` — `takeApplyWork`
  in `raft/applier.go`
- [x] `UpdateCommitIndex` / `AppendEntries` / commit-advance paths signal the applier
  instead of applying inline under the lock — `notifyApplierLocked`, a non-blocking
  send into a one-slot channel
- [x] Preserve ordering and the safety of the blocking send — a single sender, in
  index order, snapshot ahead of every command above its index
- [x] Reconcile with the `InstallSnapshot` apply path — the handler queues the
  snapshot in `pendingSnapshot` under the same lock that advanced `LastApplied`
- [x] Clean shutdown so the applier exits without racing `close(applyCh)` —
  `RaftState.Stop`, joined by `RaftNode.Kill` (R19)

**Deviation from the original plan:** `LastApplied` advances when the applier
*claims* a batch, not after each send completes. Advancing it after the send would
have left the window in which a second notification re-claims entries that are
still in flight, and would have made `InstallSnapshot`'s monotonicity guard (R5)
compare against a stale value. The trade-off — entries claimed but not delivered
are lost on a crash — costs nothing: `LastApplied` is volatile state that restarts
at the snapshot boundary, so those entries are re-applied from the log anyway.

**Affected Files:**
- `raft/applier.go` (new: the applier, the notify primitive, the claim)
- `raft/log.go` (`UpdateCommitIndex`)
- `raft/state.go` (lifecycle: `spawn`, `Stop`, the stop channel and WaitGroup)
- `raft/rpc.go` (`AppendEntries` commit path, `updateCommitIndex`, `InstallSnapshot`)
- `raft/node.go` (`Kill` joins the applier along with everything else)

---

## Medium Priority Features 🟡

### 3. Dynamic Cluster Membership ✅ Complete
**Priority:** 🟡 Medium
**Status:** Done — R14 in [KNOWN_ISSUES.md](KNOWN_ISSUES.md) is fixed
(`9da332c` / `3a82a6a` / `49e513e` / `54fba63`), and so is its follow-up R20
(the learner catch-up phase, `37a60f5` / `40f92cf`).

**Description:**
Nodes can be added to and removed from a running cluster without downtime,
through joint consensus (Raft paper §6).

**Requirements:** (all met)
- [x] Configuration change consensus (joint consensus): the configuration is a
      log entry, takes effect when received rather than when committed, and
      C_old,new → C_new needs a majority of *both* voter sets — `9da332c`,
      `3a82a6a`
- [x] Add node to running cluster — `POST /cluster/add`, `49e513e`
- [x] Remove node safely from cluster, including the leader itself, which steps
      down once C_new commits — `POST /cluster/remove`, `49e513e`
- [x] API endpoints for membership management, plus `GET /cluster/config` —
      `49e513e`
- [x] Automatic peer discovery updates: addresses travel inside the
      configuration entry and the transport's address book follows it, so no
      node's flags need editing — `49e513e`
- [x] Configuration survives truncation, compaction, `InstallSnapshot` and
      restart — `9da332c`, `54fba63`
- [x] Only one change at a time; a removed server cannot disrupt the cluster
      (§6's RequestVote rule) — `3a82a6a`, `49e513e`
- [x] Learner / non-voting catch-up phase: an added server goes into
      `ClusterConfig.Learners`, is replicated to but counted by no quorum, and
      the leader promotes it to a voter once it has caught up — `37a60f5`,
      `40f92cf` (R20)

**Remaining (tracked separately):**
- Permanent learners / read replicas are out of scope: a learner here is only a
  transient catch-up state, and its only exits are promotion and removal.
- `configAtIndexLocked` (`raft/membership.go`) walks the log backwards on every
  recompute (O(n) per truncation/append of a configuration entry). Fine at this
  project's log sizes; a cached "index of the latest configuration entry" would
  remove the scan.
- `-join` stays rejected (R12): joining is granted by the leader, not asserted
  by the joining node. `ClusterManager`'s `/cluster/join|leave|nodes` in
  `network/discovery.go` are untouched and still not reflected in the Raft
  quorum.

**Related Files:**
- `raft/membership.go` (new)
- `raft/rpc.go`, `raft/readindex.go`, `raft/state.go`, `raft/node.go` (quorum
  and configuration paths)
- `main.go` (`/cluster/add`, `/cluster/remove`, `/cluster/config`)
- [docs/api.md](docs/api.md) (endpoints and the procedure for adding a node)

**References:**
- Raft Paper Section 6: Cluster membership changes
- Raft dissertation Chapter 4

---

### 4. Authentication & Authorization
**Priority:** 🟡 Medium
**Estimated Effort:** Medium (1-2 weeks)
**Status:** Not Started

**Description:**
Add security features to protect the cluster and data.

**Requirements:**
- API key authentication
- TLS/SSL support for HTTP API
- TLS for Raft RPC communication
- Basic ACL (Access Control Lists) for keys
- Client certificate authentication (mTLS)
- Role-based access control (optional)

**Implementation Steps:**
1. Add TLS configuration options
2. Implement API key middleware
3. Add TLS support to HTTP server
4. Add TLS support to Raft transport
5. Implement basic ACL system
6. Add authentication to all endpoints
7. Create admin tools for credential management
8. Write security documentation

**Related Files:**
- `auth/middleware.go` (new)
- `auth/acl.go` (new)
- `network/tls.go` (new)
- `config/config.go` (add auth config)
- `docs/security.md` (new)

---

### 5. Backup & Restore
**Priority:** 🟡 Medium
**Estimated Effort:** Small (1 week)
**Status:** Partially Implemented

**Current State:**
Basic backup functionality exists via `FileStorage.CopyTo()` method.

**Requirements:**
- Full cluster backup
- Incremental backup support
- Point-in-time recovery
- Export to S3/cloud storage
- Automated backup scheduling
- Backup verification
- Restore from backup API

**Implementation Steps:**
1. Create backup service
2. Add `/admin/backup` endpoint
3. Implement incremental backup logic
4. Add cloud storage integration (S3, GCS)
5. Create restore utility
6. Add backup scheduling
7. Implement backup verification
8. Write backup/restore documentation

**Related Files:**
- `backup/service.go` (new)
- `backup/cloud.go` (new)
- `main.go` (add backup endpoints)
- `persistence/file_storage.go` (extend backup methods)
- `docs/backup.md` (new)

---

### 6. Read Optimization
**Priority:** 🟡 Medium
**Estimated Effort:** Medium (1-2 weeks)
**Status:** Partially Implemented — ReadIndex gives linearizable leader reads and the old lease-based path was removed (group D closed, `b3b21a4`/`60fd631`). Follower reads with bounded staleness and a per-request consistency level are still open.

**Description:**
Optimize read operations to reduce latency and increase throughput.

**Requirements:**
- ReadIndex implementation for linearizable reads
- Lease-based reads (bypass consensus for fresh reads)
- Follower reads with bounded staleness
- Configuration for read consistency level
- Read-only query optimization

**Implementation Steps:**
1. Implement ReadIndex mechanism
2. Add lease-based reads for leader
3. Implement follower read with staleness bounds
4. Add consistency level to API (strong/bounded/eventual)
5. Optimize read path in KVStore
6. Add read caching (optional)
7. Benchmark read performance improvements
8. Document read consistency guarantees

**Related Files:**
- `raft/read.go` (new)
- `kvstore/store.go` (optimize reads)
- `config/config.go` (read consistency config)
- `docs/consistency.md` (new)

**References:**
- Raft dissertation Section 6.4: Processing read-only queries

---

## Low Priority Features 🟢

### 7. Transaction Support
**Priority:** 🟢 Low
**Estimated Effort:** Large (3-4 weeks)
**Status:** Not Started

**Description:**
Add multi-key transaction support with ACID guarantees.

**Requirements:**
- Multi-key atomic operations
- Compare-And-Swap (CAS) operations
- Transaction log and rollback
- Isolation levels (serializable by default)
- Optimistic concurrency control
- Transaction API (BEGIN/COMMIT/ROLLBACK)

**Implementation Steps:**
1. Design transaction protocol
2. Implement transaction coordinator
3. Add transaction log entries
4. Implement CAS operations
5. Add conflict detection and resolution
6. Create transaction API endpoints
7. Add transaction timeout handling
8. Write transaction tests
9. Document transaction semantics

**Related Files:**
- `transaction/coordinator.go` (new)
- `transaction/log.go` (new)
- `kvstore/store.go` (add transaction support)
- `docs/transactions.md` (new)

---

### 8. Advanced Query Features
**Priority:** 🟢 Low
**Estimated Effort:** Medium (2-3 weeks)
**Status:** Not Started — note that a client-side `Batch`/`PutBatch`/`GetBatch` already
exists in `kvstore/client.go`; it used to silently misbehave against the server (no
`/kv/batch` route; requests fell through to the plain PUT handler as an empty write),
but as of R11 (fixed in `e71926a`) the client returns `ErrBatchNotImplemented` without
sending a request, and the server returns 501 for any method on `/kv/batch`. See
[KNOWN_ISSUES.md](KNOWN_ISSUES.md) (R11) before building a real batch endpoint.

**Description:**
Add advanced querying capabilities beyond simple key-value operations.

**Requirements:**
- Range queries (get keys in range)
- Prefix search (keys starting with prefix)
- Batch operations (multi-get, multi-put, multi-delete)
- TTL (Time To Live) for keys
- Key expiration and automatic cleanup
- Secondary indexes (optional)
- Filtering and sorting (optional)

**Implementation Steps:**
1. Add range scan to storage layer
2. Implement prefix search algorithm
3. Add batch operation APIs
4. Implement TTL tracking system
5. Add background expiration cleaner
6. Create query optimization layer
7. Add pagination support
8. Benchmark query performance
9. Document query API

**Related Files:**
- `kvstore/query.go` (new)
- `kvstore/ttl.go` (new)
- `kvstore/store.go` (extend operations)
- `docs/queries.md` (new)

---

### 9. Configuration Management
**Priority:** 🟢 Low
**Estimated Effort:** Small (1 week)
**Status:** Partially Implemented — `ElectionTimeout`/`HeartbeatTimeout` are now
wired into `raft.Timing` and `LoadConfig` default-fills a file-loaded config from
`DefaultConfig()` (see [KNOWN_ISSUES.md](KNOWN_ISSUES.md), R16, fixed). Still
outstanding: `SnapshotInterval` and `LogLevel` remain declared in
`config/config.go` but read by nothing — no reload, no env vars, no config API
endpoint. Any of those is still open work for this item.

**Description:**
Improve configuration management and runtime configurability.

**Requirements:**
- Dynamic configuration reload (SIGHUP)
- Environment variable support
- Configuration validation improvements
- Hot reload for non-critical settings
- Configuration versioning
- Configuration API endpoint
- Config file templates and examples

**Implementation Steps:**
1. Add environment variable parsing
2. Implement config reload handler
3. Add `/admin/config` endpoint
4. Separate hot-reloadable vs restart-required configs
5. Add config validation warnings
6. Create config examples for common scenarios
7. Document all configuration options
8. Add config migration tool

**Related Files:**
- `config/config.go` (enhance validation)
- `config/reload.go` (new)
- `config/env.go` (new)
- `main.go` (add SIGHUP handler)
- `examples/configs/` (new directory)
- `docs/configuration.md` (enhance)

---

### 10. Client Libraries
**Priority:** 🟢 Low
**Estimated Effort:** Medium (2 weeks per language)
**Status:** Not Started

**Description:**
Create official client libraries for easy integration.

**Requirements:**
- Go client library with advanced features
- Python client library
- JavaScript/TypeScript client library
- Automatic leader detection and failover
- Connection pooling
- Retry logic with exponential backoff
- Consistent hashing for client-side sharding (future)

**Implementation Steps:**
1. Design client API
2. Implement Go client with all features
3. Add automatic leader discovery
4. Implement retry and timeout logic
5. Create Python client (if needed)
6. Create JavaScript client (if needed)
7. Add comprehensive examples
8. Write client documentation
9. Publish to package registries

**Related Files:**
- `client/go/` (new)
- `client/python/` (new)
- `client/javascript/` (new)
- `docs/client-libraries.md` (new)

---

## Performance Enhancements

### 11. Performance Optimizations
**Priority:** 🟡 Medium
**Estimated Effort:** Ongoing
**Status:** Continuous Improvement

**Areas for Optimization:**
- Batch writes for better throughput
- Pipelining for Raft RPCs
- Zero-copy serialization
- Memory pooling for allocations
- Async persistence (write-behind cache)
- Compression for large values
- Network buffer optimization

**Benchmarking:**
- Throughput tests (ops/sec)
- Latency tests (p50, p90, p99, p999)
- Concurrent client tests
- Large cluster tests (10+ nodes)
- Long-running stability tests

**Related Files:**
- `tests/performance/` (enhance)
- `examples/benchmark/` (benchmarking procedures)

---

## Testing & Quality

### 12. Testing Enhancements
**Priority:** 🟡 Medium
**Estimated Effort:** Ongoing
**Status:** Continuous Improvement

**Test Coverage Goals:**
- Unit test coverage: 80%+
- Integration test coverage: comprehensive scenarios
- Chaos testing (random failures)
- Fuzz testing for edge cases
- Long-running soak tests
- Network partition simulation
- Byzantine fault testing (optional)

**Test Infrastructure:**
- CI/CD pipeline (GitHub Actions)
- Automated test runs on PR
- Performance regression detection
- Test result reporting

**Related Files:**
- `tests/chaos/` (new)
- `tests/fuzz/` (new)
- `.github/workflows/` (new)

---

### 12.5. Follow-ups filed after the 2026-09 re-audit work
**Priority:** 🟢 Low (all P3)
**Status:** Defects done; the code-quality items are open — filed 2026-09-07
during the R20 work (PR #33), except R28 (2026-12-28, while fixing R22 and R23)
and R29 (2026-12-30, while fixing R28)

Defects with a KNOWN_ISSUES.md ID (details and evidence are in the R21–R26,
R28 and R29 rows there):
- [x] R21 — `main_test.go`'s `newTestHTTPServer` cleanup ran `kvs.Close()`
      before `node.Kill()`, the reverse of the R19 shutdown order; the source of
      the rare `-race` failure of `TestHandleKVBatchPathReturns501` — `0c467a1`
- [x] R23 — `sendSnapshotToPeer` advanced `MatchIndex` without calling
      `updateCommitIndex`, unlike the AppendEntries reply path — `03b5ab3`. A
      running leader never had a commit waiting on this; see the R23 row.
- [x] R26 — `AppendEntries` answered a failed term persist with zero
      `ConflictIndex`/`ConflictTerm`, which the leader read as "resend from
      index 1" (or send a snapshot) — `4554f72`
- [x] R22 — learner promotion could starve under sustained writes (see item 3)
      — `91421f7`
- [x] R24 — an `InstallSnapshot` transfer holds the peer's replication slot, so
      that peer got no AppendEntries/heartbeat until the transfer ended; it now
      gets empty ones alongside — `545e193`
- [x] R25 — a stalled snapshot transfer from the same leader and term was kept
      in the receiver's `pendingChunks` indefinitely; it is dropped after 10
      seconds without a chunk — `8b3152c`. There is no size cap, on purpose; see
      the R25 row.
- [x] R28 — the leader took any reply to the last chunk of a snapshot as
      "installed" and advanced `MatchIndex`, even when the follower failed to
      save it, or restarted and lost the earlier chunks; now only an accepted
      AppendEntries moves `MatchIndex` — `3390782`
- [x] R29 — the reverse: when the reply to the last chunk was lost, the leader
      kept resending the first chunk of a snapshot the follower already had, and
      the follower stayed behind until the leader changed — `318a3e8`

Code-quality items without an ID (no behavior defect):
- [ ] No scenario in `sim/`'s seed exploration (`TestExplore`) sends a snapshot;
      `sim/snapshot_test.go` only plays fixed cases. A throwaway scenario that
      crashed the follower and broke its disk during transfers found R29 within
      35 seeds, so a permanent one is worth having.
- [ ] `TakeSnapshot` and `InstallSnapshotFromData` in `raft/snapshot.go` are a
      second implementation of the snapshot paths that only tests call; the RPC
      path (`sendSnapshotToPeer` / `InstallSnapshot`) is the one that runs. Merge
      into the RPC path or delete.
- [ ] `network/discovery.go`'s `ClusterManager` is dead weight on the membership
      path (see item 3 and R12). Delete or fold its address-book role into the
      configuration.
- [ ] `examples/simple-cluster/demo.sh` Step 4 asks `localhost:9080/leader`
      directly (lines ~122-127) while the rest of the script uses
      `find_leader_port`; it prints a wrong or empty answer if node1 is down.
- [ ] `docs/textbook.md` chapter 6 still says the SA4011 finding exists; it is
      fixed (R17, `91b0f7c`). Its status table (synced at `e183622`) also still
      lists R16/R18/R20 as open. The file is frozen, so this is a note, not an
      edit; `KNOWN_ISSUES.md` is the authority.
- `SnapshotInterval` / `LogLevel` in `config.Config` stay reserved and unread
  (R16, documented) — listed here only so the list is complete.

---

## Documentation

### 13. Documentation Improvements
**Priority:** 🟡 Medium
**Estimated Effort:** Ongoing
**Status:** Continuous Improvement

**Documentation Needs:**
- Architecture diagrams
- Sequence diagrams for key operations
- Deployment best practices
- Capacity planning guide
- Migration guide (upgrades)
- Disaster recovery procedures
- FAQ section
- Video tutorials (optional)

**Related Files:**
- `docs/architecture.md` (enhance)
- `docs/best-practices.md` (new)
- `docs/capacity-planning.md` (new)
- `docs/disaster-recovery.md` (new)
- `docs/faq.md` (new)

---

## Project Milestones

### v1.0 (Correct Core)
- [x] Basic Raft implementation
- [x] Key-value operations
- [x] Persistence
- [x] All confirmed safety issues in [KNOWN_ISSUES.md](KNOWN_ISSUES.md) fixed (groups A/B/C/D/E done; R1-R20 from the 2026-09-06 re-audit also done). The follow-ups R21-R26 filed on 2026-09-07 are done too, and so are R28 and R29, found while fixing those (item 12.5). That is not a claim that unaudited paths are clean
- [x] Log compaction reworked and wired
- [ ] Monitoring
- [x] Documentation verified against code (2026-07 overhaul)
- [ ] Test coverage 80%+

### v1.1 (Enhanced Operations)
- [ ] Dynamic membership
- [ ] Authentication & Authorization
- [ ] Backup & Restore
- [ ] Advanced monitoring

### v1.2 (Performance & Features)
- [ ] Read optimizations
- [ ] Transaction support
- [ ] Advanced queries
- [ ] Client libraries

### v2.0 (Enterprise Features)
- [ ] Multi-region support
- [ ] Geographic replication
- [ ] Advanced security
- [ ] Enterprise dashboard

---

## Contributing

If you'd like to contribute to any of these features:

1. Check the feature status in this document
2. Review related documentation and design discussions
3. Open an issue to discuss your approach
4. Submit a PR with tests and documentation
5. See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines

---

## Notes

- **Priority** levels may change based on user feedback and production needs
- **Estimated Effort** is approximate and may vary
- Some features may be combined or split as development progresses
- Performance optimizations are ongoing throughout all releases

---

Last Updated: 2026-08-31
Maintained by: Rosetta Development Team
