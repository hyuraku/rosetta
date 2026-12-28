package sim

import (
	"slices"
	"testing"
	"time"
)

// pingPong has A ping every other node once, and every node answer a ping with
// a pong. It returns everything the network did, in order.
func pingPong(seed uint64, cfg NetworkConfig) []NetworkEvent {
	s := NewScheduler()
	n := NewNetwork(s, seed, cfg)
	// Deliberately not in ID order: the order of a broadcast must not depend
	// on the order of registration.
	for _, id := range []string{"C", "A", "B"} {
		n.Register(id, func(m Message) {
			if m.Payload == "ping" {
				n.Send(id, m.From, "pong")
			}
		})
	}
	n.Broadcast("A", "ping")
	s.Run()
	return n.Trace()
}

// indexOf returns the position of the first event of that kind and payload
// traveling between those nodes, or -1.
func indexOf(trace []NetworkEvent, kind EventKind, from, to, payload string) int {
	return slices.IndexFunc(trace, func(e NetworkEvent) bool {
		return e.Kind == kind && e.Message.From == from && e.Message.To == to && e.Message.Payload == payload
	})
}

// The completion criterion of Step 2 in
// docs/deterministic-simulation-testing-plan.md. Rather than hard-code a seed
// for each case, search for one, then replay it.
func TestPingPongCasesReplayFromTheirSeed(t *testing.T) {
	cfg := NetworkConfig{
		MinDelay: time.Millisecond,
		MaxDelay: 10 * time.Millisecond,
		DropRate: 0.2,
	}
	tests := []struct {
		name    string
		matches func(trace []NetworkEvent) bool
	}{
		{"C's pong overtakes B's", func(trace []NetworkEvent) bool {
			pingB := indexOf(trace, Sent, "A", "B", "ping")
			pingC := indexOf(trace, Sent, "A", "C", "ping")
			pongB := indexOf(trace, Delivered, "B", "A", "pong")
			pongC := indexOf(trace, Delivered, "C", "A", "pong")
			return pingB < pingC && pongC != -1 && pongC < pongB
		}},
		{"a dropped ping gets no pong", func(trace []NetworkEvent) bool {
			return indexOf(trace, Dropped, "A", "B", "ping") != -1 &&
				indexOf(trace, Sent, "B", "A", "pong") == -1
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const seeds = 1000
			for seed := range uint64(seeds) {
				first := pingPong(seed, cfg)
				if !tt.matches(first) {
					continue
				}
				t.Logf("seed %d", seed)
				for _, e := range first {
					t.Log(e)
				}
				if second := pingPong(seed, cfg); !slices.Equal(first, second) {
					t.Fatalf("seed %d gave two traces:\n%v\n%v", seed, first, second)
				}
				return
			}
			t.Fatalf("none of %d seeds produced this case", seeds)
		})
	}
}

// Replaying a seed proves nothing if every seed gives the same trace.
func TestSeedsChangeTheTrace(t *testing.T) {
	cfg := NetworkConfig{MinDelay: time.Millisecond, MaxDelay: 10 * time.Millisecond}
	if first, second := pingPong(1, cfg), pingPong(2, cfg); slices.Equal(first, second) {
		t.Fatalf("seeds 1 and 2 gave the same trace: %v", first)
	}
}

func TestBroadcastSendsInNodeIDOrder(t *testing.T) {
	n := NewNetwork(NewScheduler(), 1, NetworkConfig{})
	for _, id := range []string{"D", "B", "A", "C"} {
		n.Register(id, func(Message) {})
	}
	n.Broadcast("B", "ping")

	var got []string
	for _, e := range n.Trace() {
		got = append(got, e.Message.To)
	}
	if want := []string{"A", "C", "D"}; !slices.Equal(got, want) {
		t.Fatalf("broadcast went to %v, want %v", got, want)
	}
}

func TestDelayStaysWithinBounds(t *testing.T) {
	cfg := NetworkConfig{MinDelay: 2 * time.Millisecond, MaxDelay: 4 * time.Millisecond}
	s := NewScheduler()
	n := NewNetwork(s, 1, cfg)
	n.Register("A", func(Message) {})
	n.Register("B", func(Message) {})
	for range 1000 {
		n.Send("A", "B", "ping") // all sent at time zero
	}
	s.Run()

	delivered := 0
	for _, e := range n.Trace() {
		if e.Kind != Delivered {
			continue
		}
		delivered++
		if e.At < cfg.MinDelay || e.At > cfg.MaxDelay {
			t.Fatalf("%v is outside [%v, %v]", e, cfg.MinDelay, cfg.MaxDelay)
		}
	}
	if delivered != 1000 {
		t.Fatalf("delivered %d messages with no drops configured, want 1000", delivered)
	}
}

// Changing only the drop rate must not reshuffle the delays of the messages
// that still get through, or narrowing down a failing seed would be hopeless.
func TestDropRateDoesNotChangeDelays(t *testing.T) {
	arrivals := func(dropRate float64) map[uint64]time.Duration {
		s := NewScheduler()
		n := NewNetwork(s, 1, NetworkConfig{MaxDelay: time.Second, DropRate: dropRate})
		n.Register("A", func(Message) {})
		n.Register("B", func(Message) {})
		for range 100 {
			n.Send("A", "B", "ping")
		}
		s.Run()
		at := make(map[uint64]time.Duration)
		for _, e := range n.Trace() {
			if e.Kind == Delivered {
				at[e.Message.ID] = e.At
			}
		}
		return at
	}

	all, some := arrivals(0), arrivals(0.5)
	if len(some) == 0 || len(some) >= len(all) {
		t.Fatalf("%d of %d messages survived a drop rate of 0.5", len(some), len(all))
	}
	for id, at := range some {
		if at != all[id] {
			t.Fatalf("message %d arrives at %v with drops, %v without", id, at, all[id])
		}
	}
}

func TestNetworkMisusePanics(t *testing.T) {
	tests := []struct {
		name string
		use  func(n *Network)
	}{
		{"unknown sender", func(n *Network) { n.Send("X", "A", "ping") }},
		{"unknown receiver", func(n *Network) { n.Send("A", "X", "ping") }},
		{"duplicate node", func(n *Network) { n.Register("A", func(Message) {}) }},
		{"delay bounds reversed", func(*Network) {
			NewNetwork(NewScheduler(), 1, NetworkConfig{MinDelay: 2, MaxDelay: 1})
		}},
		{"negative delay", func(*Network) {
			NewNetwork(NewScheduler(), 1, NetworkConfig{MinDelay: -1})
		}},
		{"drop rate above one", func(*Network) {
			NewNetwork(NewScheduler(), 1, NetworkConfig{DropRate: 1.1})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := NewNetwork(NewScheduler(), 1, NetworkConfig{})
			n.Register("A", func(Message) {})
			defer func() {
				if recover() == nil {
					t.Fatal("did not panic")
				}
			}()
			tt.use(n)
		})
	}
}
