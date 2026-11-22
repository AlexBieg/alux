package subagent

import "github.com/alexbieg/alux/internal/agent"

// recordWritePrompt is empty without a record store, so no prompt names a tool the agent was not given.
func recordWritePrompt() string {
	if len(agent.SubagentRecordTools()) == 0 {
		return ""
	}
	return "Never store a finding in the record store that you did not check by running or reading something you can name, and never store a guess, a secret, anything about a person, or anything the code, jj or gh already shows."
}

// recordToolNames are the record tools a subagent that can write is allowed to call.
func recordToolNames() []string {
	if len(agent.SubagentRecordTools()) == 0 {
		return nil
	}
	return []string{"vault_record", "vault_record_read"}
}

func addRecordHandlers(handlers map[string]agent.Handler, name string) {
	for _, set := range []map[string]agent.Handler{agent.RecordReadHandlers(), agent.SubagentRecordHandlers(name)} {
		for tool, handler := range set {
			handlers[tool] = handler
		}
	}
}
