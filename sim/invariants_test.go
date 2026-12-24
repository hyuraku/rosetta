package sim

import (
	"strings"
	"testing"
)

func TestCheckElectionSafety(t *testing.T) {
	tests := []struct {
		name      string
		elections []Election
		mentions  []string // nil when the history is safe
	}{
		{"no elections", nil, nil},
		{"one leader per term", []Election{{Term: 1, Node: "A"}, {Term: 2, Node: "B"}}, nil},
		{"same leader in two terms", []Election{{Term: 1, Node: "A"}, {Term: 2, Node: "A"}}, nil},
		{"two leaders in one term", []Election{{Term: 3, Node: "A"}, {Term: 3, Node: "B"}}, []string{"3", "A", "B"}},
		{
			"another term in between",
			[]Election{{Term: 3, Node: "A"}, {Term: 4, Node: "C"}, {Term: 3, Node: "B"}},
			[]string{"3", "A", "B"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckElectionSafety(tt.elections)
			if tt.mentions == nil {
				if err != nil {
					t.Fatalf("a safe history was rejected: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("the violation was not detected")
			}
			for _, want := range tt.mentions {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not mention %q", err, want)
				}
			}
		})
	}
}

func TestCheckStateMachineSafety(t *testing.T) {
	x := Applied{Node: "A", Index: 7, Term: 1, Command: "x"}
	tests := []struct {
		name    string
		applied []Applied
		safe    bool
	}{
		{"nothing applied", nil, true},
		{"same entry on two nodes", []Applied{x, {Node: "B", Index: 7, Term: 1, Command: "x"}}, true},
		{"different indexes", []Applied{x, {Node: "B", Index: 8, Term: 1, Command: "y"}}, true},
		{"different command", []Applied{x, {Node: "B", Index: 7, Term: 1, Command: "y"}}, false},
		{"same command from another term", []Applied{x, {Node: "B", Index: 7, Term: 2, Command: "x"}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckStateMachineSafety(tt.applied)
			if tt.safe != (err == nil) {
				t.Fatalf("error = %v, want safe = %v", err, tt.safe)
			}
			if err == nil {
				return
			}
			for _, want := range []string{"index 7", "A", "B"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not mention %q", err, want)
				}
			}
		})
	}
}
