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
