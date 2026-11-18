package main

import (
	"strings"
	"testing"

	"github.com/alexbieg/alux/internal/ask"
	"github.com/alexbieg/alux/internal/registry"
	"github.com/alexbieg/alux/internal/workers"
)

const replySelf = "session-1"

func replyChildren(parent string) []registry.Info {
	return []registry.Info{{PID: 42, Worker: "ABC-1", ParentSession: parent}}
}

func parkedOn(id string, allowOther bool) func(int) (workers.Prompt, bool) {
	return func(int) (workers.Prompt, bool) {
		return workers.Prompt{ID: id, Kind: "question", Question: &ask.Question{
			Question: "Which base?", Options: []ask.Option{{Label: "main"}, {Label: "@-"}}, AllowOther: allowOther,
		}}, true
	}
}

type sentAnswer struct {
	calls int
	id    string
	a     *ask.Answer
}

func (s *sentAnswer) answer(resolved bool) answerFunc {
	return func(_ int, id string, _ bool, a *ask.Answer) (bool, error) {
		s.calls++
		s.id, s.a = id, a
		return resolved, nil
	}
}

func TestWorkerReplySendsTheGivenIDNotTheOneParkedNow(t *testing.T) {
	var sent sentAnswer
	in := workerReplyInput{Key: "abc-1", ID: "42-1", Answer: "main"}
	_, err := replyWorker(in, replySelf, replyChildren(replySelf), parkedOn("42-2", false), sent.answer(false), nil)
	if sent.id != "42-1" {
		t.Errorf("the reply was sent for prompt %q, want the agent's 42-1", sent.id)
	}
	if err == nil || err.Error() != "that question was already answered or has moved on" {
		t.Errorf("a reply to a question that moved on gave %v", err)
	}
}

func TestWorkerReplyTakesFreeTextOnlyWhenTheQuestionAllowsIt(t *testing.T) {
	var refused sentAnswer
	in := workerReplyInput{Key: "ABC-1", ID: "42-1", Answer: "a branch of its own"}
	if _, err := replyWorker(in, replySelf, replyChildren(replySelf), parkedOn("42-1", false), refused.answer(true), nil); err == nil || refused.calls != 0 {
		t.Errorf("free text for a question without AllowOther gave %v after %d answer calls", err, refused.calls)
	}

	var sent sentAnswer
	if _, err := replyWorker(in, replySelf, replyChildren(replySelf), parkedOn("42-1", true), sent.answer(true), nil); err != nil {
		t.Fatal(err)
	}
	if sent.a == nil || !sent.a.Custom || sent.a.Note != "a branch of its own" {
		t.Errorf("free text with AllowOther was sent as %+v, want Custom with the text as its note", sent.a)
	}
}

func TestWorkerReplyRefusesAWorkerThisSessionDidNotStart(t *testing.T) {
	var sent sentAnswer
	asked := false
	parked := func(int) (workers.Prompt, bool) { asked = true; return workers.Prompt{}, false }
	in := workerReplyInput{Key: "ABC-1", ID: "42-1", Answer: "main"}
	_, err := replyWorker(in, replySelf, replyChildren("session-2"), parked, sent.answer(true), nil)
	if err == nil || !strings.Contains(err.Error(), "not started by this session") || asked || sent.calls != 0 {
		t.Errorf("another session's worker gave %v (fetched %t, answered %d times)", err, asked, sent.calls)
	}
}

func TestWorkerReplyReachesAnAdoptedPlainSessionByItsPID(t *testing.T) {
	var sent sentAnswer
	children := []registry.Info{{PID: 43, ParentSession: replySelf}}
	in := workerReplyInput{Key: "43", ID: "43-1", Answer: "main"}
	if _, err := replyWorker(in, replySelf, children, parkedOn("43-1", false), sent.answer(true), nil); err != nil || sent.calls != 1 {
		t.Errorf("a reply to an adopted session by pid gave %v after %d answer calls", err, sent.calls)
	}
}
