package sim

import "fmt"

// CheckElectionSafety returns an error naming the term and both nodes if two
// different nodes were elected in the same term (Raft paper §5.2, Election
// Safety), and nil otherwise. elections is the whole history so far, in order.
func CheckElectionSafety(elections []Election) error {
	leaders := make(map[int]string) // by term
	for _, e := range elections {
		if first, ok := leaders[e.Term]; ok && first != e.Node {
			return fmt.Errorf("term %d has two leaders: %s and %s", e.Term, first, e.Node)
		}
		leaders[e.Term] = e.Node
	}
	return nil
}

// CheckStateMachineSafety returns an error naming the index and both nodes if
// two nodes applied different entries at the same log index (Raft paper §5.4.3,
// State Machine Safety), and nil otherwise. The term is compared as well as the
// command, since the no-ops of two terms look alike.
func CheckStateMachineSafety(applied []Applied) error {
	entries := make(map[int]Applied) // the first one seen at each index
	for _, a := range applied {
		first, ok := entries[a.Index]
		if !ok {
			entries[a.Index] = a
			continue
		}
		if first.Term != a.Term || first.Command != a.Command {
			return fmt.Errorf("index %d was applied as %q (term %d) by %s but %q (term %d) by %s",
				a.Index, first.Command, first.Term, first.Node, a.Command, a.Term, a.Node)
		}
	}
	return nil
}
