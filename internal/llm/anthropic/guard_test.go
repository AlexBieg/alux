package anthropic

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const (
	module = "github.com/alexbieg/alux/"
	sdkPkg = "github.com/anthropics/anthropic-sdk-go"
)

// stillImporting shrinks as each package moves to llm's neutral types; it must end empty.
var stillImporting = []string{
	"cmd/alux",
	"internal/agent",
	"internal/events",
	"internal/flow",
	"internal/mcpclient",
	"internal/mine",
	"internal/orchestrator",
	"internal/procs",
	"internal/prs",
	"internal/resolve",
	"internal/session",
	"internal/skillrun",
	"internal/subagent",
	"internal/ui",
}

// Direct imports only: every package that builds a provider reaches the SDK transitively.
func TestOnlyTheAdapterImportsTheSDK(t *testing.T) {
	out, err := exec.Command("go", "list", "-f",
		`{{.ImportPath}} {{join .Imports " "}} {{join .TestImports " "}} {{join .XTestImports " "}}`,
		module+"...").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	importing := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		pkg := strings.TrimPrefix(fields[0], module)
		if pkg == "internal/llm/anthropic" {
			continue
		}
		if slices.ContainsFunc(fields[1:], func(imp string) bool { return strings.HasPrefix(imp, sdkPkg) }) {
			importing[pkg] = true
		}
	}
	for pkg := range importing {
		if !slices.Contains(stillImporting, pkg) {
			t.Errorf("%s imports %s; speak internal/llm's types and leave the SDK to internal/llm/anthropic", pkg, sdkPkg)
		}
	}
	for _, pkg := range stillImporting {
		if !importing[pkg] {
			t.Errorf("%s no longer imports the SDK; remove it from stillImporting", pkg)
		}
	}
}
