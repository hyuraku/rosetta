package sim

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"time"
)

// Message is one message between two simulated nodes. IDs count up from 1 in
// the order messages are sent.
type Message struct {
	ID       uint64
	From, To string
	Payload  any
}

// EventKind says what happened to a message.
type EventKind string

const (
	Sent      EventKind = "sent"
	Dropped   EventKind = "dropped" // recorded at the instant of sending
	Delivered EventKind = "delivered"
)

// NetworkEvent is one line of a Network's trace. Two events can be compared
// with == as long as their payloads can.
type NetworkEvent struct {
	At      time.Duration
	Kind    EventKind
	Message Message
}

func (e NetworkEvent) String() string {
	m := e.Message
	return fmt.Sprintf("%v %s #%d %s->%s %v", e.At, e.Kind, m.ID, m.From, m.To, m.Payload)
}

// NetworkConfig sets how messages are delayed and lost. The zero value
// delivers everything, at the virtual instant it was sent.
type NetworkConfig struct {
	MinDelay, MaxDelay time.Duration // both inclusive
	DropRate           float64       // from 0 (never) to 1 (always)
}

// Network carries messages between nodes in virtual time. Its seed alone
// decides which messages are lost and how long the others take, so messages
// may overtake each other. Like the Scheduler it runs on, it is not safe for
// concurrent use.
type Network struct {
	scheduler *Scheduler
	rng       *rand.Rand
	cfg       NetworkConfig
	nodeIDs   []string // sorted; never range over handlers, map order is random
	handlers  map[string]func(Message)
	isolated  map[string]bool
	lastID    uint64
	trace     []NetworkEvent
	onEvent   func(NetworkEvent) // may be nil

	// extraDelay, if set, is added to a message's random delay, so a test can
	// make one kind of message slow.
	extraDelay func(Message) time.Duration
}

// NewNetwork returns a Network with no nodes that delivers through scheduler.
// It panics if cfg makes no sense.
func NewNetwork(scheduler *Scheduler, seed uint64, cfg NetworkConfig) *Network {
	if cfg.MinDelay < 0 || cfg.MaxDelay < cfg.MinDelay {
		panic(fmt.Sprintf("sim: invalid delay range [%v, %v]", cfg.MinDelay, cfg.MaxDelay))
	}
	if !(cfg.DropRate >= 0 && cfg.DropRate <= 1) { // written to reject NaN too
		panic(fmt.Sprintf("sim: drop rate %v is not between 0 and 1", cfg.DropRate))
	}
	//nolint:gosec // G404: a simulation needs a repeatable RNG, not a crypto one
	rng := rand.New(rand.NewPCG(seed, 0))
	return &Network{
		scheduler: scheduler,
		rng:       rng,
		cfg:       cfg,
		handlers:  make(map[string]func(Message)),
		isolated:  make(map[string]bool),
	}
}

// Register adds a node, whose handler is called with each message delivered to
// it. It panics if the ID is taken.
func (n *Network) Register(id string, handler func(Message)) {
	i, taken := slices.BinarySearch(n.nodeIDs, id)
	if taken {
		panic(fmt.Sprintf("sim: node %q is already registered", id))
	}
	n.nodeIDs = slices.Insert(n.nodeIDs, i, id)
	n.handlers[id] = handler
}

// Send sends one message, which is either dropped now or delivered later by
// the scheduler. It panics if either node is not registered.
func (n *Network) Send(from, to string, payload any) {
	for _, id := range []string{from, to} {
		if _, ok := n.handlers[id]; !ok {
			panic(fmt.Sprintf("sim: node %q is not registered", id))
		}
	}
	n.lastID++
	m := Message{ID: n.lastID, From: from, To: to, Payload: payload}
	n.record(Sent, m)

	// Draw both numbers for every message, dropped or not, so that changing
	// the drop rate or isolating a node leaves the delays of the remaining messages alone.
	dropped := n.rng.Float64() < n.cfg.DropRate
	delay := n.cfg.MinDelay + time.Duration(n.rng.Int64N(int64(n.cfg.MaxDelay-n.cfg.MinDelay)+1))
	if dropped || n.isolated[from] || n.isolated[to] {
		n.record(Dropped, m)
		return
	}
	if n.extraDelay != nil {
		delay += n.extraDelay(m)
	}
	n.scheduler.After(delay, func() {
		n.record(Delivered, m)
		n.handlers[to](m)
	})
}

// Broadcast sends payload from one node to every other, in node ID order.
func (n *Network) Broadcast(from string, payload any) {
	for _, to := range n.nodeIDs {
		if to != from {
			n.Send(from, to, payload)
		}
	}
}

// Isolate drops every message sent to or from a node from now on. Messages
// already on their way still arrive.
func (n *Network) Isolate(id string) { n.isolated[id] = true }

// Reconnect undoes Isolate.
func (n *Network) Reconnect(id string) { delete(n.isolated, id) }

// Heal reconnects every node and stops dropping messages. Delays stay.
func (n *Network) Heal() {
	clear(n.isolated)
	n.cfg.DropRate = 0
}

// Trace returns everything that has happened to every message, in order.
func (n *Network) Trace() []NetworkEvent {
	return slices.Clone(n.trace)
}

func (n *Network) record(kind EventKind, m Message) {
	e := NetworkEvent{At: n.scheduler.Now(), Kind: kind, Message: m}
	n.trace = append(n.trace, e)
	if n.onEvent != nil {
		n.onEvent(e)
	}
}
