package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/anthropics/anthropic-sdk-go"
)

// TodoTool is answered by the harness for any agent with a Todos list, ahead of the policy.
const TodoTool = "todo"

type TodoStatus string

const (
	TodoPending TodoStatus = "pending"
	TodoActive  TodoStatus = "in_progress"
	TodoDone    TodoStatus = "done"
)

type TodoItem struct {
	ID     int
	Text   string
	Status TodoStatus
}

// Todos is one agent's checklist. Ids are never reused, so a stale id fails rather than hitting another item.
type Todos struct {
	// Changed is called with the new list after every change; nil is fine.
	Changed func([]TodoItem)

	mu    sync.Mutex
	items []TodoItem
	next  int
}

func (t *Todos) Items() []TodoItem {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]TodoItem(nil), t.items...)
}

// Clear empties the list; ids keep counting up.
func (t *Todos) Clear() {
	t.mu.Lock()
	t.items = nil
	t.mu.Unlock()
	t.changed()
}

func (t *Todos) changed() {
	if t.Changed != nil {
		t.Changed(t.Items())
	}
}

type todoOp struct {
	Op     string `json:"op"`
	ID     int    `json:"id"`
	Text   string `json:"text"`
	Reason string `json:"reason"`
}

// apply runs every op or none of them, and returns the list as it stood before each clear.
func (t *Todos) apply(ops []todoOp) ([][]TodoItem, error) {
	t.mu.Lock()
	items, next := append([]TodoItem(nil), t.items...), t.next
	var cleared [][]TodoItem
	for i, op := range ops {
		if op.Op == "clear" {
			if len(items) == 0 {
				t.mu.Unlock()
				return nil, fmt.Errorf("op %d (clear): the list is already empty; no op in this call was applied", i+1)
			}
			cleared, items = append(cleared, items), nil
			continue
		}
		if err := applyOp(&items, &next, op); err != nil {
			t.mu.Unlock()
			return nil, fmt.Errorf("op %d (%s): %w; no op in this call was applied", i+1, op.Op, err)
		}
	}
	t.items, t.next = items, next
	t.mu.Unlock()
	t.changed()
	return cleared, nil
}

func applyOp(items *[]TodoItem, next *int, op todoOp) error {
	if op.Op == "add" {
		text := strings.TrimSpace(op.Text)
		if text == "" {
			return fmt.Errorf("add needs text")
		}
		*next++
		*items = append(*items, TodoItem{ID: *next, Text: text, Status: TodoPending})
		return nil
	}
	i := -1
	for j, it := range *items {
		if it.ID == op.ID {
			i = j
		}
	}
	if i < 0 {
		return fmt.Errorf("no item %d on the list", op.ID)
	}
	switch op.Op {
	case "start":
		(*items)[i].Status = TodoActive
	case "done":
		(*items)[i].Status = TodoDone
	case "remove":
		if strings.TrimSpace(op.Reason) == "" {
			return fmt.Errorf("remove needs a reason")
		}
		*items = append((*items)[:i], (*items)[i+1:]...)
	default:
		return fmt.Errorf("unknown op; use add, start, done, remove or clear")
	}
	return nil
}

func (t *Todos) Open() bool {
	for _, it := range t.Items() {
		if it.Status != TodoDone {
			return true
		}
	}
	return false
}

func (t *Todos) Render() string { return renderTodos(t.Items()) }

func renderTodos(items []TodoItem) string {
	if len(items) == 0 {
		return "The todo list is empty."
	}
	var b strings.Builder
	for _, it := range items {
		fmt.Fprintf(&b, "%s %d %s\n", TodoMark(it.Status), it.ID, it.Text)
	}
	return strings.TrimRight(b.String(), "\n")
}

// Reminder is the list to attach to a prompt, or "" when nothing on it is open.
func (t *Todos) Reminder() string {
	if t == nil || !t.Open() {
		return ""
	}
	return "Your todo list (☐ pending, ◐ in progress, ☑ done):\n" + t.Render()
}

func TodoMark(s TodoStatus) string {
	switch s {
	case TodoActive:
		return "◐"
	case TodoDone:
		return "☑"
	}
	return "☐"
}

var todoParam = anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
	Name: TodoTool,
	Description: anthropic.String("Keep a checklist of the pieces of work you have taken on, when a task has several steps. " +
		"The harness holds the list: add returns a new item's id, and every call returns the whole list. Several ops go in " +
		"one call and apply all or none. Mark an item in_progress with start when you begin it and done as soon as it is " +
		"finished, not in a batch at the end. remove needs a reason, for an item that no longer applies. clear empties " +
		"the whole list, showing the user its final state: call it once the list is done or abandoned. The list is " +
		"attached to each new user message while anything on it is open."),
	InputSchema: anthropic.ToolInputSchemaParam{
		Properties: map[string]any{
			"ops": map[string]any{
				"type":     "array",
				"minItems": 1,
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"op":     map[string]any{"type": "string", "enum": []string{"add", "start", "done", "remove", "clear"}},
						"text":   map[string]any{"type": "string", "description": "add: the piece of work, in a short line."},
						"id":     map[string]any{"type": "integer", "description": "start, done, remove: the item's id."},
						"reason": map[string]any{"type": "string", "description": "remove: why the item no longer applies."},
					},
					"required": []string{"op"},
				},
			},
		},
		Required:    []string{"ops"},
		ExtraFields: map[string]any{"additionalProperties": false},
	},
}}

func (a *Agent) todo(call Call, cb Callbacks) anthropic.ContentBlockParamUnion {
	var in struct {
		Ops []todoOp `json:"ops"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return failed(call.ID, err)
	}
	if len(in.Ops) == 0 {
		return failed(call.ID, fmt.Errorf("todo needs at least one op"))
	}
	cleared, err := a.Todos.apply(in.Ops)
	if err != nil {
		return anthropic.NewToolResultBlock(call.ID, err.Error()+"\n\n"+a.Todos.Render(), true)
	}
	for _, items := range cleared {
		cb.toolResult(call.ID, "todo list cleared", renderTodos(items), KindSkill)
	}
	return ok(call.ID, a.Todos.Render())
}
