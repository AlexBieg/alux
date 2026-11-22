package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
)

func todoCall(t *testing.T, a *Agent, ops ...map[string]any) (string, bool) {
	t.Helper()
	input, _ := json.Marshal(map[string]any{"ops": ops})
	return resultOf(a.runTool(context.Background(), Call{ID: "t1", Name: TodoTool, Input: input}, Callbacks{}))
}

func TestTheTodoToolIsAnsweredAheadOfAPolicyThatRefusesEverything(t *testing.T) {
	a := &Agent{Policy: &Rules{}, Todos: &Todos{}}

	text, isError := todoCall(t, a, map[string]any{"op": "add", "text": "write the handler"})
	if isError || text != "☐ 1 write the handler" {
		t.Errorf("result (error %v) = %q, want the new list", isError, text)
	}
	offered := slices.ContainsFunc(a.tools(), func(p anthropic.ToolUnionParam) bool { return p.OfTool != nil && p.OfTool.Name == TodoTool })
	if !offered {
		t.Error("an agent with a list is not offered the todo tool")
	}
	if slices.ContainsFunc((&Agent{}).tools(), func(p anthropic.ToolUnionParam) bool { return p.OfTool != nil && p.OfTool.Name == TodoTool }) {
		t.Error("an agent with no list is offered the todo tool")
	}
}

func TestATodoCallWithOneBadOpAppliesNone(t *testing.T) {
	a := &Agent{Todos: &Todos{}}
	todoCall(t, a, map[string]any{"op": "add", "text": "one"})

	text, isError := todoCall(t, a,
		map[string]any{"op": "done", "id": 1},
		map[string]any{"op": "add", "text": "two"},
		map[string]any{"op": "remove", "id": 1},
	)
	if !isError || !strings.Contains(text, "op 3 (remove): remove needs a reason") {
		t.Errorf("result (error %v) does not name the bad op:\n%s", isError, text)
	}
	if got := a.Todos.Items(); len(got) != 1 || got[0].Status != TodoPending {
		t.Errorf("list = %+v, want the one pending item untouched", got)
	}
}

func TestARemovedItemsIDIsNeverReused(t *testing.T) {
	a := &Agent{Todos: &Todos{}}
	todoCall(t, a, map[string]any{"op": "add", "text": "one"}, map[string]any{"op": "add", "text": "two"})
	todoCall(t, a, map[string]any{"op": "remove", "id": 2, "reason": "folded into one"})

	text, _ := todoCall(t, a, map[string]any{"op": "add", "text": "three"})
	if text != "☐ 1 one\n☐ 3 three" {
		t.Errorf("list = %q, want the new item numbered 3", text)
	}
	if _, isError := todoCall(t, a, map[string]any{"op": "done", "id": 2}); !isError {
		t.Error("checking off a removed id succeeded")
	}
}
