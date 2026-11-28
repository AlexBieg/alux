package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexbieg/alux/internal/llm"
)

func TestASubagentRecordIsConstrainedAndReadsAsUnreviewed(t *testing.T) {
	t.Setenv("ALUX_RECORDS", filepath.Join(t.TempDir(), "records.db"))

	run := func(handler Handler, name string, input map[string]any) (string, bool) {
		raw, _ := json.Marshal(input)
		res := handler(context.Background(), Call{ID: "c", Name: name, Input: raw}, Callbacks{})
		var out string
		for _, c := range res.Content {
			if c.Kind == llm.BlockText {
				out += c.Text
			}
		}
		return out, res.IsError
	}
	main := RecordHandlers()["vault_record"]
	coder := SubagentRecordHandlers("coder")["vault_record"]
	src := map[string]any{"type": "observation", "ref": "test"}
	if out, isErr := run(main, "vault_record", map[string]any{"op": "entity", "entity": map[string]any{"type": "repo", "name": "acme/app", "sensitivity": "normal"}}); isErr {
		t.Fatal(out)
	}
	claim := func(extra map[string]any) map[string]any {
		in := map[string]any{"op": "add", "kind": "claim", "subject": "acme/app", "title": "Tests need the race flag", "sensitivity": "normal", "source": src}
		for k, v := range extra {
			in[k] = v
		}
		return in
	}

	for name, in := range map[string]map[string]any{
		"no verified_how": claim(nil),
		"a decision":      claim(map[string]any{"kind": "decision", "attrs": map[string]any{"chosen": "x", "verified_how": "read it"}}),
		"a supersession":  claim(map[string]any{"attrs": map[string]any{"verified_how": "ran it"}, "supersedes": "rec_0123456789abcdef"}),
		"not an add":      {"op": "event", "record": "rec_0123456789abcdef", "event": "dropped", "reason": "x"},
	} {
		if out, isErr := run(coder, "vault_record", in); !isErr {
			t.Errorf("%s was stored: %q", name, out)
		}
	}

	if out, isErr := run(coder, "vault_record", claim(map[string]any{"confidence": "high", "attrs": map[string]any{"verified_how": "ran go test -race ./..."}})); isErr {
		t.Fatalf("a checked claim: %q", out)
	}
	if out, isErr := run(main, "vault_record", claim(map[string]any{"title": "Lint runs in CI only"})); isErr {
		t.Fatalf("main claim: %q", out)
	}

	read, _ := run(RecordReadHandlers()["vault_record_read"], "vault_record_read", map[string]any{"op": "about", "subject": "acme/app"})
	for _, line := range strings.Split(read, "\n") {
		switch {
		case strings.Contains(line, "Tests need the race flag"):
			if !strings.Contains(line, "medium confidence") || !strings.Contains(line, "unreviewed") {
				t.Errorf("coder claim reads %q, want medium confidence and unreviewed", line)
			}
		case strings.Contains(line, "Lint runs in CI only"):
			if strings.Contains(line, "unreviewed") {
				t.Errorf("main claim reads %q, want no unreviewed mark", line)
			}
		}
	}
}
