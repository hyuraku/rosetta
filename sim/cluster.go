package sim

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"rosetta/raft"
)

// applyBuffer is how many committed entries a node may deliver in one event.
// The buffer is emptied after every event.
const applyBuffer = 1024

// ClusterConfig describes a simulated Raft cluster.
type ClusterConfig struct {
	NodeIDs []string // the voters
	// Joining nodes run, but are not members until the leader adds them.
	Joining []string
	Network NetworkConfig
	Timing  raft.Timing // zero fields take raft.DefaultTiming
	// MaxEvents fails a run that has not finished by then. Zero means
	// defaultMaxEvents.
	MaxEvents int
	// LoseSaves breaks every disk on purpose: saves report success but keep
	// nothing. It exists to prove that violations are caught and reported.
	LoseSaves bool
}

// defaultMaxEvents is far above what any scenario needs (a few thousand), so
// only a run that makes no progress in virtual time gets there.
const defaultMaxEvents = 1_000_000

// Election records that a node was seen as leader of a term for the first time.
type Election struct {
	At   time.Duration
	Term int
	Node string
}

// Applied records that a node delivered a committed log entry to its state
// machine. Run counts the node's starts from 1; a restarted node applies its
// log again from the beginning.
type Applied struct {
	At      time.Duration
	Node    string
	Run     int
	Index   int
	Term    int
	Command string
}

func (a Applied) String() string {
	return fmt.Sprintf("%s applied index %d: %q (term %d)", a.Node, a.Index, a.Command, a.Term)
}

// Cluster runs real raft.RaftNodes in virtual time. The seed decides the
// election timeouts and what the network does, and nothing else varies.
//
// Raft sends each RPC from a goroutine of its own and blocks there for the
// reply. The Cluster lets exactly one of those run at a time: it hands over
// control, and gets it back when the goroutine finishes or starts waiting for a
// reply. The Go runtime is therefore never left with a choice to make.
type Cluster struct {
	seed      uint64
	scheduler *Scheduler
	network   *Network
	timing    raft.Timing
	voters    []string
	nodeIDs   []string // sorted, joining nodes included
	nodes     map[string]*process
	crashed   []*process // replaced by a restart, kept for Close

	running  *task // the goroutine in control, nil when it is the caller's
	lastCall uint64
	calls    map[uint64]*call
	closing  bool

	maxEvents int
	loseSaves bool
	events    int
	recent    []note
	elections []Election
	applied   []Applied

	// beforeReply, if set, runs just before a reply reaches the node that is
	// waiting for it, so a test can squeeze something in between.
	beforeReply func(from, to string, reply any)
}

// NewCluster starts a cluster whose nodes are all followers at time zero. Call
// Close when done with it.
func NewCluster(seed uint64, cfg *ClusterConfig) *Cluster {
	s := NewScheduler()
	c := &Cluster{
		seed:      seed,
		scheduler: s,
		network:   NewNetwork(s, seed, cfg.Network),
		timing:    cfg.Timing,
		maxEvents: cmp.Or(cfg.MaxEvents, defaultMaxEvents),
		loseSaves: cfg.LoseSaves,
		voters:    cfg.NodeIDs,
		nodeIDs:   slices.Sorted(slices.Values(slices.Concat(cfg.NodeIDs, cfg.Joining))),
		nodes:     make(map[string]*process),
		calls:     make(map[uint64]*call),
	}
	c.network.onEvent = func(e NetworkEvent) { c.note(e) }
	for i, id := range c.nodeIDs {
		c.network.Register(id, func(m Message) { c.receive(id, m) })
		// Stream 0 of the seed is the network's; each node has its own, so one
		// node drawing more numbers does not disturb the others.
		//nolint:gosec // G404, G115: a repeatable RNG is the point; i is small
		rng := rand.New(rand.NewPCG(seed, uint64(i)+1))
		c.nodes[id] = c.startProcess(id, 1, rng, &disk{})
	}
	return c
}

// Now returns the virtual time.
func (c *Cluster) Now() time.Duration { return c.scheduler.Now() }

// Isolate cuts a node off from the others, without stopping it.
func (c *Cluster) Isolate(id string) {
	c.note(id + " isolated")
	c.network.Isolate(id)
}

// Reconnect undoes Isolate.
func (c *Cluster) Reconnect(id string) {
	c.note(id + " reconnected")
	c.network.Reconnect(id)
}

// Heal reconnects every node and stops dropping messages.
func (c *Cluster) Heal() {
	c.note("network healed")
	c.network.Heal()
}

// Propose asks a node to append a command, and returns the index and term it
// was given. It reports false if the node does not believe it is the leader. An
// accepted command may still be lost.
func (c *Cluster) Propose(node, command string) (index, term int, accepted bool) {
	p := c.nodes[node]
	if p.dead {
		return 0, 0, false
	}
	index, term, isLeader, err := p.Start(command)
	return index, term, isLeader && err == nil && !p.dead
}

// Applied returns every log entry applied by any node so far, in order.
func (c *Cluster) Applied() []Applied { return slices.Clone(c.applied) }

// Elections returns every election won so far, in order.
func (c *Cluster) Elections() []Election { return slices.Clone(c.elections) }

// NetworkTrace returns everything the network has done, in order, as text that
// can be compared between runs.
func (c *Cluster) NetworkTrace() []string {
	var lines []string
	for _, e := range c.network.trace {
		lines = append(lines, e.String())
	}
	return lines
}

// RunUntil runs events until done reports true, or for at most limit of virtual
// time, and returns whether done was reached. It checks the election and apply
// histories after every event and stops at the first violation, or at the event
// limit. Those errors are of type *Failure.
func (c *Cluster) RunUntil(limit time.Duration, done func() bool) (bool, error) {
	deadline := c.Now() + limit
	for !done() {
		if c.events >= c.maxEvents {
			return false, c.fail("the limit of %d events was reached", c.maxEvents)
		}
		c.events++ // before the event, so that its notes carry its number
		if !c.scheduler.StepUntil(deadline) {
			c.events--
			return false, nil
		}
		c.observe()
		if err := errors.Join(CheckElectionSafety(c.elections), CheckStateMachineSafety(c.applied)); err != nil {
			return false, c.fail("%w", err)
		}
	}
	return true, nil
}

// Close lets every outstanding RPC time out and stops the nodes, so that no
// goroutine is left behind.
func (c *Cluster) Close() {
	c.closing = true
	c.scheduler.Run() // finite: timers no longer fire and RPCs fail at once
	for _, id := range c.nodeIDs {
		c.nodes[id].Kill()
	}
	for _, p := range c.crashed {
		p.Kill()
	}
}

// observe brings both histories up to date, which empties the apply channels.
func (c *Cluster) observe() {
	for _, id := range c.nodeIDs {
		p := c.nodes[id]
		if p.dead {
			continue
		}
		term, isLeader := p.GetState()
		if isLeader && !slices.ContainsFunc(c.elections, func(e Election) bool {
			return e.Term == term && e.Node == id
		}) {
			c.elections = append(c.elections, Election{At: c.Now(), Term: term, Node: id})
			c.note(fmt.Sprintf("%s became leader of term %d", id, term))
		}
		for len(p.applyCh) > 0 {
			msg := <-p.applyCh
			if msg.SnapshotValid { // stands for many entries, so it is not one in the history
				c.note(fmt.Sprintf("%s installed a snapshot up to index %d", id, msg.SnapshotIndex))
				continue
			}
			a := Applied{
				At: c.Now(), Node: id, Run: p.run,
				Index: msg.CommandIndex, Term: msg.CommandTerm, Command: fmt.Sprint(msg.Command),
			}
			c.applied = append(c.applied, a)
			c.note(a)
		}
	}
}

// task is a goroutine that runs only between a receive on resume and a send on
// yield.
type task struct {
	resume, yield chan struct{}
}

// start schedules fn to run as a task, at this instant but not before the
// current event ends: raft starts goroutines while holding its locks.
func (c *Cluster) start(fn func()) {
	c.scheduler.After(0, func() {
		t := &task{resume: make(chan struct{}), yield: make(chan struct{})}
		go func() {
			<-t.resume
			fn()
			t.yield <- struct{}{}
		}()
		c.switchTo(t)
	})
}

// switchTo gives control to t until it finishes or parks.
func (c *Cluster) switchTo(t *task) {
	c.running = t
	t.resume <- struct{}{}
	<-t.yield
	c.running = nil
}

// park gives control back to the scheduler until something switches to t.
func (t *task) park() {
	t.yield <- struct{}{}
	<-t.resume
}

// call is an RPC whose sender is parked waiting for it.
type call struct {
	from   *process
	sender *task
	reply  any
	err    error
}

// rpcMessage is the payload of a request or of its reply.
type rpcMessage struct {
	call    uint64
	isReply bool
	body    any // a pointer to one of raft's Args or Reply types
}

// String prints the content rather than the pointer, which differs every run.
func (m rpcMessage) String() string {
	body, err := json.Marshal(m.body)
	if err != nil {
		panic(fmt.Sprintf("sim: marshal %T: %v", m.body, err))
	}
	return fmt.Sprintf("call=%d %T %s", m.call, m.body, body)
}

// send performs one RPC from the running task, parking it until the reply
// arrives or the deadline passes.
func (c *Cluster) send(ctx context.Context, from *process, to string, args any) (any, error) {
	if from.stopped() {
		return nil, context.Canceled
	}
	if c.running == nil {
		panic("sim: an RPC must be sent from a goroutine started by raft")
	}
	timeout, ok := ctx.Value(timeoutKey{}).(time.Duration)
	if !ok {
		panic("sim: the RPC context does not come from the simulated runtime")
	}
	c.lastCall++
	id := c.lastCall
	pending := &call{from: from, sender: c.running}
	c.calls[id] = pending
	c.network.Send(from.id, to, rpcMessage{call: id, body: args})
	c.scheduler.After(timeout, func() { c.finish(id, nil, context.DeadlineExceeded) })
	pending.sender.park()
	return pending.reply, pending.err
}

// finish resumes the sender of a call, unless it already has its answer.
func (c *Cluster) finish(id uint64, reply any, err error) {
	pending, ok := c.calls[id]
	if !ok {
		return
	}
	delete(c.calls, id)
	pending.reply, pending.err = reply, err
	c.switchTo(pending.sender)
}

// receive handles a message delivered to a node.
func (c *Cluster) receive(id string, m Message) {
	node := c.nodes[id]
	if node.stopped() {
		return
	}
	msg := m.Payload.(rpcMessage)
	if msg.isReply {
		if pending, ok := c.calls[msg.call]; ok && pending.from != node {
			return // meant for the process that ran before a restart
		}
		if c.beforeReply != nil {
			c.beforeReply(m.From, id, msg.body)
		}
		c.finish(msg.call, msg.body, nil)
		return
	}
	var reply any
	var err error
	switch args := msg.body.(type) {
	case *raft.RequestVoteArgs:
		r := &raft.RequestVoteReply{}
		reply, err = r, node.RequestVote(args, r)
	case *raft.AppendEntriesArgs:
		r := &raft.AppendEntriesReply{}
		reply, err = r, node.AppendEntries(args, r)
	case *raft.InstallSnapshotArgs:
		r := &raft.InstallSnapshotReply{}
		node.GetRaftState().InstallSnapshot(args, r)
		reply = r
	default:
		panic(fmt.Sprintf("sim: unknown RPC %T", args))
	}
	if err != nil || node.dead { // it may have crashed while handling this
		return // the sender times out
	}
	c.network.Send(id, m.From, rpcMessage{call: msg.call, isReply: true, body: reply})
}

// transport is one node's raft.RPCTransport.
type transport struct{ from *process }

func (t transport) SendRequestVote(
	ctx context.Context, target string, args *raft.RequestVoteArgs,
) (*raft.RequestVoteReply, error) {
	return sendTyped[raft.RequestVoteReply](ctx, t, target, args)
}

func (t transport) SendAppendEntries(
	ctx context.Context, target string, args *raft.AppendEntriesArgs,
) (*raft.AppendEntriesReply, error) {
	return sendTyped[raft.AppendEntriesReply](ctx, t, target, args)
}

func (t transport) SendInstallSnapshot(
	ctx context.Context, target string, args *raft.InstallSnapshotArgs,
) (*raft.InstallSnapshotReply, error) {
	return sendTyped[raft.InstallSnapshotReply](ctx, t, target, args)
}

func sendTyped[Reply any](ctx context.Context, t transport, target string, args any) (*Reply, error) {
	reply, err := t.from.cluster.send(ctx, t.from, target, args)
	if err != nil {
		return nil, err
	}
	return reply.(*Reply), nil
}

// runtime is one node's raft.Runtime.
type runtime struct{ node *process }

func (r runtime) Now() time.Time       { return time.Unix(0, 0).Add(r.node.cluster.Now()) }
func (r runtime) Int63n(n int64) int64 { return r.node.rng.Int64N(n) }
func (r runtime) Go(fn func())         { r.node.cluster.start(fn) }

func (r runtime) AfterFunc(d time.Duration, fn func()) raft.Timer {
	t := &timer{node: r.node, fn: fn}
	t.Reset(d)
	return t
}

type timeoutKey struct{}

// WithTimeout only records the timeout; Cluster.send enforces it in virtual
// time. A real deadline would make the outcome depend on the machine's speed.
func (runtime) WithTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithCancel(context.WithValue(context.Background(), timeoutKey{}, d))
}

// timer is a virtual time.AfterFunc. The scheduler cannot cancel an event, so
// each Reset or Stop moves to a new generation, and events of older ones do
// nothing when they come due.
type timer struct {
	node       *process
	fn         func()
	generation uint64
	armed      bool
}

func (t *timer) Reset(d time.Duration) bool {
	wasArmed := t.Stop()
	t.armed = true
	generation := t.generation
	t.node.cluster.scheduler.After(d, func() {
		if t.generation != generation || t.node.stopped() {
			return
		}
		t.armed = false
		t.fn()
	})
	return wasArmed
}

func (t *timer) Stop() bool {
	wasArmed := t.armed
	t.armed = false
	t.generation++
	return wasArmed
}
