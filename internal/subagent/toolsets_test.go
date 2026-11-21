package subagent

import (
	"context"
	"testing"

	"github.com/alexbieg/alux/internal/agent"
	"github.com/anthropics/anthropic-sdk-go"
)

func TestNoAgentIsOfferedAVaultReadOrMigrationTool(t *testing.T) {
	root := t.TempDir()
	prTool := anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{Name: "pr_diff"}}
	noop := func(context.Context, agent.Call, agent.Callbacks) anthropic.ContentBlockParamUnion {
		return anthropic.ContentBlockParamUnion{}
	}
	lists := map[string][]anthropic.ToolUnionParam{
		"main":        agent.BuiltinTools(),
		"research":    Research().Tools(),
		"verifier":    Verifier().Tools(),
		"digest":      digestTools(),
		"navigator":   Navigator().Tools(),
		"planner":     Planner(root).Tools(),
		"coder":       coderDef(root, nil).Tools(),
		"pair":        pairedCoderDef(root, nil).Tools(),
		"review":      Reviewer([]anthropic.ToolUnionParam{prTool}, map[string]agent.Handler{"pr_diff": noop}).Tools(),
		"walkthrough": chatDef(func() string { return "" }).Tools(),
		"curator":     curatorTools(),
	}
	gone := map[string]bool{"vault_search": true, "vault_read": true, "vault_migration": true}
	for agentName, tools := range lists {
		for _, tool := range tools {
			if name := *tool.GetName(); gone[name] {
				t.Errorf("%s is offered %s", agentName, name)
			}
		}
	}
}
