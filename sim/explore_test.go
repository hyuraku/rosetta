package sim

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	seedStart = flag.Uint64("sim.start", 0, "first seed TestExplore runs")
	seedCount = flag.Uint64("sim.seeds", 200, "how many seeds TestExplore runs per scenario")
	loseSaves = flag.Bool("sim.lose-saves", false, "break the disks so that TestExplore has to fail")
	// The environment variable works with "go test ./...", where a flag would be
	// passed to packages that do not know it.
	reportDir  = flag.String("sim.report", os.Getenv("SIM_REPORT"), "directory for a JSON report of each failure")
	replayFile = flag.String("sim.replay", "", "report that TestReplayReport reproduces")
)

// report is all it takes to reproduce a failure on another machine.
type report struct {
	Commit    string         `json:"commit"`
	Go        string         `json:"go"`
	Platform  string         `json:"platform"`
	Scenario  string         `json:"scenario"`
	Config    *ClusterConfig `json:"config"`
	Failure   *Failure       `json:"failure"`
	Reproduce string         `json:"reproduce"`
}

func newReport(name string, cfg *ClusterConfig, failure *Failure) *report {
	reproduce := fmt.Sprintf("go test ./sim -run '^TestExplore$/^%s$' -sim.start=%d -sim.seeds=1", name, failure.Seed)
	if cfg.LoseSaves {
		reproduce += " -sim.lose-saves"
	}
	return &report{
		Commit: commit(), Go: goruntime.Version(), Platform: goruntime.GOOS + "/" + goruntime.GOARCH,
		Scenario: name, Config: cfg, Failure: failure, Reproduce: reproduce,
	}
}

// commit names the checked-out commit, marked "-dirty" if tracked files differ.
func commit() string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "describe", "--always", "--abbrev=40", "--dirty", "--exclude=*").Output()
	if err != nil {
		return "unknown: " + err.Error()
	}
	return strings.TrimSpace(string(out))
}

func (r *report) write(dir string) (string, error) {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("%s-%d.json", r.Scenario, r.Failure.Seed))
	return path, os.WriteFile(path, data, 0o600)
}

func readReport(path string) (*report, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	r := &report{}
	return r, json.Unmarshal(data, r)
}

// replay runs a report's scenario again and returns an error unless it fails in
// exactly the reported way: same reason, same event, same events before it.
func (r *report) replay() error {
	run, ok := scenarios[r.Scenario]
	if !ok {
		return fmt.Errorf("no scenario %q in this version", r.Scenario)
	}
	_, err := runScenario(run, r.Failure.Seed, r.Config)
	var got *Failure
	if !errors.As(err, &got) {
		return fmt.Errorf("the run did not fail; the report says: %w", r.Failure)
	}
	if got.Error() != r.Failure.Error() {
		return fmt.Errorf("the run failed differently:\n%w\nthe report says:\n%w", got, r.Failure)
	}
	return nil
}

// TestExplore runs every scenario on a range of seeds: a few in every CI run,
// new ones every night (.github/workflows/simulation.yml).
func TestExplore(t *testing.T) {
	cfg := *threeNodes
	cfg.LoseSaves = *loseSaves
	for name, run := range scenarios {
		t.Run(name, func(t *testing.T) {
			var seeds []uint64
			for i := range *seedCount {
				seeds = append(seeds, *seedStart+i)
			}
			if *seedCount > 1 { // a single seed is somebody reproducing it
				seeds = append(slices.Clone(regressionSeeds[name]), seeds...)
			}
			workers := goruntime.GOMAXPROCS(0)
			for worker := range workers {
				t.Run(fmt.Sprintf("worker-%d", worker), func(t *testing.T) {
					t.Parallel()
					for i := worker; i < len(seeds); i += workers {
						explore(t, name, run, seeds[i], &cfg)
					}
				})
			}
		})
	}
}

func explore(t *testing.T, name string, run scenario, seed uint64, cfg *ClusterConfig) {
	t.Helper()
	_, err := runScenario(run, seed, cfg)
	if err == nil {
		return
	}
	var failure *Failure
	if !errors.As(err, &failure) {
		t.Fatalf("scenario %s, seed %d: %v", name, seed, err)
	}
	r := newReport(name, cfg, failure)
	if *reportDir != "" {
		path, err := r.write(*reportDir)
		if err != nil {
			t.Errorf("write report: %v", err)
		}
		t.Logf("report: %s", path)
	}
	t.Fatalf("scenario %s at commit %s: %v\nreproduce: %s", name, r.Commit, failure, r.Reproduce)
}

// TestReplayReport checks that this checkout fails just as a report says.
func TestReplayReport(t *testing.T) {
	if *replayFile == "" {
		t.Skip("needs -sim.replay=<absolute path of a report>")
	}
	r, err := readReport(*replayFile)
	must(t, err)
	if here := commit(); here != r.Commit {
		t.Logf("the report is from commit %s, this is %s", r.Commit, here)
	}
	must(t, r.replay())
	t.Logf("reproduced: %v", r.Failure)
}

func TestScenariosReplayFromTheirSeed(t *testing.T) {
	for name, run := range scenarios {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var previous []string
			for seed := range uint64(20) {
				first, err := runScenario(run, seed, threeNodes)
				must(t, err)
				second, err := runScenario(run, seed, threeNodes)
				must(t, err)
				if !slices.Equal(first.elections, second.elections) || !slices.Equal(first.applied, second.applied) {
					t.Fatalf("seed %d gave two histories", seed)
				}
				trace := first.NetworkTrace()
				if !slices.Equal(trace, second.NetworkTrace()) {
					t.Fatalf("seed %d gave two network traces", seed)
				}
				if slices.Equal(trace, previous) {
					t.Fatalf("seeds %d and %d gave the same network trace", seed-1, seed)
				}
				previous = trace
			}
		})
	}
}

// The completion criterion of Step 6: a violation is caught, and its report
// alone is enough to see the same violation again.
func TestLostSavesAreCaughtAndReproducedFromTheReport(t *testing.T) {
	cfg := *threeNodes
	cfg.LoseSaves = true
	for seed := range uint64(100) {
		_, err := runScenario(chaos, seed, &cfg)
		var failure *Failure
		if !errors.As(err, &failure) || !strings.Contains(failure.Reason, "has two leaders") {
			continue
		}
		if len(failure.Recent) != recentEvents {
			t.Fatalf("the failure keeps %d events, want %d", len(failure.Recent), recentEvents)
		}
		path, err := newReport("chaos", &cfg, failure).write(t.TempDir())
		must(t, err)
		r, err := readReport(path)
		must(t, err)
		must(t, r.replay())

		r.Failure.Event++
		if r.replay() == nil {
			t.Fatal("replay accepted a report of another event")
		}
		return
	}
	t.Fatal("no seed made nodes that forget their votes elect two leaders")
}

func TestEventLimitNamesTheUnmetCondition(t *testing.T) {
	cfg := *threeNodes
	cfg.MaxEvents = 5
	c, err := runScenario(reelection, 1, &cfg)
	var failure *Failure
	if !errors.As(err, &failure) {
		t.Fatalf("error = %v, want a *Failure", err)
	}
	if c.events != 5 || failure.Event != 5 || failure.Waiting != "first leader" || !strings.Contains(failure.Reason, "5 events") {
		t.Fatalf("failure = %+v after %d events", failure, c.events)
	}
}
