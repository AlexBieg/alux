package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

func hash(b []byte, n int) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])[:n]
}

// answerPath keys answers by the view's text, so editing a view can never reuse its old answers.
func answerPath(root, viewText string, questions []byte, r int) string {
	return filepath.Join(root, "cache", "answers", fmt.Sprintf("%s-%s-r%d.json", hash([]byte(viewText), 16), hash(questions, 12), r))
}

// verdictPath includes the questions because identical answers (all "unknown", say) to different questions grade differently.
func verdictPath(root string, questions, answers []byte) string {
	return filepath.Join(root, "cache", "verdicts", hash(answers, 16)+"-"+hash(questions, 12)+".json")
}

// job is one answer call: a view of a session answering its questions on repeat r.
type job struct {
	view, text, answers string
	r                   int
}

// answerJobs builds every requested view of s and the answer cache file each repeat reads or writes.
func answerJobs(s *session, views []string, questions []byte, repeats int) ([]job, map[string]error) {
	var jobs []job
	errs := map[string]error{}
	for _, v := range views {
		text, err := registry[v](s)
		if err != nil {
			errs[v] = err
			continue
		}
		for r := 0; r < repeats; r++ {
			jobs = append(jobs, job{view: v, text: text, answers: answerPath(s.root, text, questions, r), r: r})
		}
	}
	return jobs, errs
}

var legacyConds = []string{"summary", "ledger2", "ledger3", "designer", "techlead", "compiler", "merged"}

// migrateCmd copies <tag>.v2.<cond>[.rN].{answers,verdicts}.json to content keys built from each view's current text.
func migrateCmd(c *config) error {
	counts := map[string]int{}
	for _, id := range c.sessions {
		s, err := loadSession(c.root, id)
		if err != nil {
			return err
		}
		qRaw, err := os.ReadFile(s.questionsPath())
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: no questions, skipped: %v\n", s.tag, err)
			continue
		}
		for _, cond := range legacyConds {
			text, err := registry[cond](s)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s %s: %v\n", s.tag, cond, err)
				continue
			}
			re := regexp.MustCompile(`^` + regexp.QuoteMeta(s.tag+".v2."+cond) + `(?:\.r(\d+))?\.answers\.json$`)
			files, _ := filepath.Glob(filepath.Join(c.root, "qa", s.tag+".v2."+cond+"*.answers.json"))
			for _, a := range files {
				m := re.FindStringSubmatch(filepath.Base(a))
				if m == nil {
					continue
				}
				r := 0
				if m[1] != "" {
					r, _ = strconv.Atoi(m[1])
				}
				aRaw, err := os.ReadFile(a)
				if err != nil {
					return err
				}
				counts[copyNew(a, aRaw, answerPath(c.root, text, qRaw, r), c.dryRun)]++
				v := a[:len(a)-len(".answers.json")] + ".verdicts.json"
				if vRaw, err := os.ReadFile(v); err == nil {
					counts[copyNew(v, vRaw, verdictPath(c.root, qRaw, aRaw), c.dryRun)]++
				}
			}
		}
	}
	verb := "copied"
	if c.dryRun {
		verb = "would copy"
	}
	fmt.Printf("%s %d, already present %d, conflicting (left alone) %d\n", verb, counts["copied"], counts["present"], counts["conflict"])
	return nil
}

// copyNew writes content to dst unless dst exists; it never overwrites or deletes.
func copyNew(src string, content []byte, dst string, dry bool) string {
	if old, err := os.ReadFile(dst); err == nil {
		if bytes.Equal(old, content) {
			return "present"
		}
		fmt.Fprintf(os.Stderr, "conflict: %s differs from existing %s\n", src, dst)
		return "conflict"
	}
	if dry {
		return "copied"
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		fail(err)
	}
	if err := os.WriteFile(dst, content, 0o644); err != nil {
		fail(err)
	}
	return "copied"
}
