package main

import (
	"fmt"
	"strings"
)

func header(s *sess, name string) string {
	return fmt.Sprintf("LEDGER (%s) · compacted steps 0-%d · every @N or @A-B names steps that can be expanded to their exact text\nworkspace %s\n\n",
		name, s.cut-1, s.workspace())
}

func (s *sess) state() []string {
	st := s.jjAtCut()
	if st == nil {
		st = s.jjFromTranscript()
	}
	if d := s.lastStat(); d != "" {
		st = append(st, "latest diff stat seen: "+d)
	}
	return st
}

// designer: inverted pyramid with per-section budgets, total max(4k, 1.2% of history).
func designerLedger(s *sess) string {
	total := max2(4000, s.raw*12/1000)
	asked := s.userTurns()
	for _, t := range s.turns {
		asked = append(asked, s.itemEvidence(t)...)
	}
	now := append(s.state(), s.checks()...)
	var dropped []string
	for _, k := range s.killedEdits() {
		dropped = append(dropped, fmt.Sprintf("%s in %s added @%d, removed @%d %s", k.name, k.path, k.added, k.gone, k.cause))
	}
	dropped = append(dropped, s.deadEnds()...)
	return header(s, "designer") +
		section("ASKED (verbatim, never collapsed)", asked) +
		section("NOW", trunc(now, total/10)) +
		section("LAST REPLY / NEXT", s.waitingOn(1500)) +
		section("RULES IN FORCE", s.rules(10)) +
		section("GLOSSARY", trunc(s.glossary(25), total/4)) +
		section("TRIED AND DROPPED", trunc(dropped, total*15/100)) +
		section("TIMELINE", s.timeline(total/4))
}

// techlead: takeover handoff, ground truth from jj, last reply kept whole.
func techleadLedger(s *sess) string {
	var obl []string
	for _, t := range s.turns {
		obl = append(obl, fmt.Sprintf("@%d USER: %s", t, s.text(t)))
		obl = append(obl, s.itemEvidence(t)...)
	}
	var ids []string
	for _, e := range s.liveOut() {
		ids = append(ids, "edited "+e)
	}
	for i := 0; i < s.cut; i++ {
		if s.ls[i].class == "read" || s.ls[i].class == "explore" {
			if d := definitions(s.ls[i], s.out(i)); d != "" {
				ids = append(ids, fmt.Sprintf("@%d read %s", i, short(d, 200)))
			}
		}
	}
	return header(s, "techlead") +
		section("Obligations (verbatim, never collapsed)", obl) +
		section("Waiting on", s.waitingOn(1<<30)) +
		section("Working copy", s.state()) +
		section("Checks", s.checks()) +
		section("Dead ends", s.deadEnds()) +
		section("Standing instructions", append(s.rules(10), s.refusals()...)) +
		section("Identifiers", trunc(ids, 4000)) +
		section("Index", s.trace())
}

// compiler: obligations, live-out state, killed edits, open worklists, live symbols, trace.
func compilerLedger(s *sess) string {
	obl := append(s.userTurns(), s.refusals()...)
	obl = append(obl, s.rules(10)...)
	if !s.running() {
		obl = append(obl, fmt.Sprintf("OPEN: the reply @%d has no user turn after it", s.cut-1))
	}
	live := append(s.state(), s.liveOut()...)
	live = append(live, s.checks()...)
	var kills []string
	for _, k := range s.killedEdits() {
		kills = append(kills, fmt.Sprintf("%s (%s) added @%d, killed @%d %s", k.name, k.path, k.added, k.gone, k.cause))
	}
	var fails []string
	for _, d := range s.deadEnds() {
		if !strings.HasPrefix(d, "red @") {
			fails = append(fails, d)
		}
	}
	kills = append(kills, fails...)
	final := s.waitingOn(1 << 30)
	return header(s, "compiler") +
		section("OBLIGATIONS (verbatim, never collapsed)", obl) +
		section("LIVE-OUT", live) +
		section("KILLED", kills) +
		section("WORKLIST (latest search whose sites were partly edited; the rest may still be due)", s.worklists(1)) +
		section("SYMBOLS (definitions later steps used)", s.symbols(3000)) +
		section("TRACE", s.trace()) +
		section("FINAL", final)
}

// merged: techlead order, plus designer's glossary and budgets and compiler's worklist and killed edits.
func mergedLedger(s *sess) string {
	total := max2(5000, s.raw*15/1000)
	var obl []string
	for _, t := range s.turns {
		obl = append(obl, fmt.Sprintf("@%d USER: %s", t, s.text(t)))
		obl = append(obl, s.itemEvidence(t)...)
	}
	obl = append(obl, s.refusals()...)
	var dead []string
	for _, k := range s.killedEdits() {
		dead = append(dead, fmt.Sprintf("%s (%s) added @%d, removed @%d %s", k.name, k.path, k.added, k.gone, k.cause))
	}
	dead = append(dead, s.deadEnds()...)
	work := append(s.state(), s.liveOut()...)
	return header(s, "merged") +
		section("Obligations (verbatim, never collapsed)", obl) +
		section("Waiting on", s.waitingOn(1<<30)) +
		section("Working copy", work) +
		section("Checks", s.checks()) +
		section("Open worklist (latest search whose sites were partly edited; the rest may still be due)", s.worklists(1)) +
		section("Tried and dropped", trunc(dead, total*15/100)) +
		section("Standing rules", s.rules(10)) +
		section("Glossary", trunc(s.glossary(25), total/5)) +
		section("Timeline", s.timeline(total/5))
}
