package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/alexbieg/alux/internal/llm"
	"github.com/alexbieg/alux/internal/records"
	"github.com/anthropics/anthropic-sdk-go"
)

// unreviewedWriters are the subagents whose records read as unreviewed.
var unreviewedWriters = []string{"coder", "pair", "research", "verifier"}

const subagentRecordDescription = `Store one durable finding about the repository for later agents: how to build or test it, a trap, a behaviour. It is marked unreviewed and capped at medium confidence until the main agent or the user supersedes it.

Only op "add", kind claim or procedure, about an entity that already exists. Put in attrs.verified_how what you ran or read to check it, such as "ran go test ./..." or "read internal/x.go:40"; a finding you inferred and did not check is refused. Search with vault_record_read first so nothing is duplicated. Store nothing that jj, gh or the code itself shows, no secrets, and nothing about people. title is one line without the subject; text is at most 600 chars. sensitivity is phi for sensitive personal data, normal otherwise.`

// SubagentRecordTools is vault_record cut down to what an unreviewed agent may write.
func SubagentRecordTools() []anthropic.ToolUnionParam {
	if records.Path() == "" {
		return nil
	}
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	enum := func(desc string, values ...string) map[string]any {
		return map[string]any{"type": "string", "enum": values, "description": desc}
	}
	return []anthropic.ToolUnionParam{{OfTool: &anthropic.ToolParam{
		Name:        "vault_record",
		Description: anthropic.String(subagentRecordDescription),
		InputSchema: anthropic.ToolInputSchemaParam{
			Properties: map[string]any{
				"op":          enum("What to do.", "add"),
				"kind":        enum("The record's kind.", "claim", "procedure"),
				"subject":     str("The existing entity this is about, by name or alias."),
				"title":       str("The one-line finding, not starting with the subject."),
				"text":        str("Up to 600 chars of why or workaround."),
				"body":        str("Prose, for a procedure only."),
				"attrs":       map[string]any{"type": "object", "description": "verified_how (required); claim: consequence, workaround; procedure: when, steps (list)."},
				"valid_from":  str("YYYY-MM-DD the finding became true, when it matters."),
				"confidence":  enum("Defaults to, and is capped at, medium.", "medium", "low"),
				"sensitivity": enum("Required. phi for sensitive personal data; normal otherwise.", "normal", "phi"),
				"source": map[string]any{
					"type":        "object",
					"description": "Where this came from.",
					"properties": map[string]any{
						"type": enum("", "url", "file", "observation", "pr", "ticket"),
						"ref":  str("A stable reference: URL, file path, PR number, ticket key, or what you observed."),
					},
					"required": []string{"type", "ref"},
				},
			},
			Required: []string{"op", "kind", "subject", "title", "sensitivity", "source"},
		},
	}}}
}

// SubagentRecordHandlers records every write as made by the named subagent.
func SubagentRecordHandlers(agentName string) map[string]Handler {
	if records.Path() == "" {
		return nil
	}
	return map[string]Handler{"vault_record": func(ctx context.Context, call Call, cb Callbacks) anthropic.ContentBlockParamUnion {
		input, err := constrainSubagentRecord(call.Input)
		if err != nil {
			return failed(call.ID, err)
		}
		call.Input = input
		return recordAs(ctx, call, cb, agentName, llm.Model())
	}}
}

// constrainSubagentRecord refuses what a subagent may not write and caps the confidence of what it may.
func constrainSubagentRecord(raw json.RawMessage) (json.RawMessage, error) {
	var in map[string]json.RawMessage
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	str := func(key string) string {
		var s string
		_ = json.Unmarshal(in[key], &s)
		return s
	}
	if str("op") != "add" {
		return nil, errors.New(`a subagent may only add: op "add"`)
	}
	if !slices.Contains([]string{"claim", "procedure"}, str("kind")) {
		return nil, errors.New("a subagent may only write a claim or a procedure")
	}
	for _, key := range []string{"supersedes", "links", "drop_links"} {
		if _, ok := in[key]; ok {
			return nil, errors.New("a subagent cannot supersede or link records: " + key)
		}
	}
	var attrs struct {
		VerifiedHow string `json:"verified_how"`
	}
	_ = json.Unmarshal(in["attrs"], &attrs)
	if strings.TrimSpace(attrs.VerifiedHow) == "" {
		return nil, errors.New("attrs.verified_how is required: say what you ran or read to check this, or do not store it")
	}
	if str("confidence") != "low" {
		in["confidence"] = json.RawMessage(`"medium"`)
	}
	return json.Marshal(in)
}
