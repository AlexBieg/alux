package subagent

import (
	"context"
	"testing"

	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/llm"
)

func TestNoAgentIsOfferedAVaultReadOrMigrationTool(t *testing.T) {
	root := t.TempDir()
	prTool := llm.ToolSpec{Name: "pr_diff"}
	noop := func(context.Context, agent.Call, agent.Callbacks) llm.Block {
		return llm.Block{}
	}
	lists := map[string][]llm.ToolSpec{
		"main":        agent.BuiltinTools(),
		"research":    Research(nil).Tools(),
		"verifier":    Verifier().Tools(),
		"digest":      digestTools(),
		"navigator":   Navigator().Tools(),
		"planner":     Planner(root).Tools(),
		"coder":       coderDef(root, nil).Tools(),
		"pair":        pairedCoderDef(root, nil).Tools(),
		"review":      Reviewer([]llm.ToolSpec{prTool}, map[string]agent.Handler{"pr_diff": noop}).Tools(),
		"walkthrough": chatDef(func() string { return "" }).Tools(),
		"curator":     curatorTools(),
	}
	gone := map[string]bool{"vault_search": true, "vault_read": true, "vault_migration": true}
	for agentName, tools := range lists {
		for _, tool := range tools {
			if name := tool.Name; gone[name] {
				t.Errorf("%s is offered %s", agentName, name)
			}
		}
	}
}
