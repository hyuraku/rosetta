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
