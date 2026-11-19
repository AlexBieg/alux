package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
)

func fixture(tools int) []step {
	steps := []step{
		{ev: event{Kind: "user", Text: "please fix the flaky test"}},
		{ev: event{Kind: "text", Text: "I will look at the runner first."}},
	}
	for i := 0; i < tools; i++ {
		steps = append(steps, step{ev: event{Kind: "tool", Name: "bash",
			Input:  json.RawMessage(fmt.Sprintf(`{"command":"cmd-%d"}`, i)),
			Output: fmt.Sprintf("output-%03d", i)}})
	}
	return steps
}

func TestAnswerCacheKeyFollowsViewText(t *testing.T) {
	questions := []byte(`{"questions":[{"category":"goal","question":"q","answer":"a"}]}`)
	key := func(steps []step) string {
		s := &session{root: "/cache-root", tag: "sess_4", steps: steps, cut: len(steps)}
		jobs, errs := answerJobs(s, []string{"masking"}, questions, 1)
		if len(errs) > 0 || len(jobs) != 1 {
			t.Fatalf("jobs %v, errors %v", jobs, errs)
		}
		return jobs[0].answers
	}
	before := key(fixture(2))
	if again := key(fixture(2)); again != before {
		t.Fatalf("same view text gave keys %s and %s", before, again)
	}
	edited := fixture(2)
	edited[0].ev.Text = "please fix the flaky test, and the lint"
	if after := key(edited); after == before {
		t.Fatalf("edited view text reused answer key %s", before)
	}
}

func TestMaskingKeepsProseAndInputsAndOmitsOnlyOldOutputs(t *testing.T) {
	steps := fixture(15)
	cut := len(steps)
	view := masking(steps, cut)
	for _, want := range []string{"[0] USER: please fix the flaky test", "[1] ASSISTANT: I will look at the runner first."} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q", want)
		}
	}
	for i := 2; i < cut; i++ {
		k := i - 2
		if !strings.Contains(view, fmt.Sprintf(`TOOL bash {"command":"cmd-%d"}`, k)) {
			t.Errorf("step %d lost its tool input", i)
		}
		kept := strings.Contains(view, fmt.Sprintf("output-%03d", k))
		if old := i < cut-maskWindow; kept == old {
			t.Errorf("step %d (cut %d): output kept=%v", i, cut, kept)
		}
	}
	if n := strings.Count(view, "[output omitted: 10 chars]"); n != cut-maskWindow-2 {
		t.Errorf("%d outputs omitted, want %d", n, cut-maskWindow-2)
	}
}

func TestSignTestPValues(t *testing.T) {
	for _, c := range []struct {
		wins, losses int
		want         float64
	}{
		{8, 0, 0.0078125},
		{0, 8, 0.0078125},
		{9, 1, 0.021484375},
		{5, 5, 1},
		{0, 0, 1},
	} {
		if got := signTest(c.wins, c.losses); math.Abs(got-c.want) > 1e-12 {
			t.Errorf("signTest(%d, %d) = %v, want %v", c.wins, c.losses, got, c.want)
		}
	}
}

func TestCoverageCountsTwoNewerSentencesThatEachExplainHalf(t *testing.T) {
	v := []float32{0.7071, 0.7071, 0}
	seen := [][]float32{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}
	if got := coverage(v, seen, 1); got > 0.51 {
		t.Errorf("k=1 coverage = %.2f, want about 0.5: one sentence explains half", got)
	}
	if got := coverage(v, seen, 2); got < 0.99 {
		t.Errorf("k=2 coverage = %.2f, want about 1: the two together explain all of it", got)
	}
}

func TestCoverageIgnoresACombinationThatNeedsANegativeWeight(t *testing.T) {
	v := []float32{1, 0, 0}
	seen := [][]float32{{0.8, 0.6, 0}, {0.6, 0.8, 0}}
	if got := coverage(v, seen, 2); got > 0.65 {
		t.Errorf("coverage = %.2f, want the best single sentence (0.64): reaching v needs a negative weight", got)
	}
}
