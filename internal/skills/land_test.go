package skills

import "testing"

func land(t *testing.T, landRun map[string]any) NodeResult {
	t.Helper()
	data, err := Builtin("dev-land.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Parse("dev-land", data)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Bind(s, map[string]any{"id": "a", "name": "Add a", "bookmark": "acme-a", "base": "main"}, started, home)
	if err != nil {
		t.Fatal(err)
	}
	log := []Event{
		call("land_run", landRun),
		{Tool: "bash", Input: []byte(`{"command":"jj describe acme-a -m \"Add a\""}`), Commands: []string{`jj describe acme-a -m "Add a"`}},
		call(editorTool, map[string]any{"command": "insert", "path": verdictDir + "/changes.md", "insert_line": 0, "insert_text": "- a kxyzpqrs\n"}),
	}
	return node(t, Check(r, log, Env{}), "land")
}

func TestLandingNeedsALandRunOntoTheChangesBaseAndBookmark(t *testing.T) {
	if n := land(t, map[string]any{"run": 41}); n.State != Pending {
		t.Fatalf("a bare land_run left land %s, want pending", n.State)
	}
	if n := land(t, map[string]any{"run": 41, "base": "main", "bookmark": "acme-a"}); n.State != Done {
		t.Fatalf("land_run with base and bookmark left land %s %v, want done", n.State, n.Missing)
	}
}
