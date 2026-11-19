package main

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	bootstrapResamples = 2000
	bootstrapSeed      = 1
)

var rank = map[string]int{"wrong": 0, "unknown": 1, "partial": 2, "correct": 3}

var verdictOrder = []string{"correct", "partial", "unknown", "wrong"}

var distinctCategories = []string{"goal", "decision", "instruction", "tried_and_dropped", "current_state", "next_step", "identifier"}

func readQuestions(raw []byte) ([]question, error) {
	var qs struct{ Questions []question }
	err := jsonPart(string(raw), &qs)
	return qs.Questions, err
}

func scoreCmd(c *config) error {
	if c.dryRun {
		return scoreDryRun(c)
	}
	billed := map[string][2]int{}
	add := func(m string, in, out int) {
		b := billed[m]
		billed[m] = [2]int{b[0] + in, b[1] + out}
	}
	need := func(path string) error {
		if c.key == "" {
			return fmt.Errorf("ANTHROPIC_API_KEY unset and %s is not cached", path)
		}
		return nil
	}
	var failures []string
	for _, id := range c.sessions {
		s, err := loadSession(c.root, id)
		if err != nil {
			return err
		}
		if contains(c.views, "summary") {
			_, err := cached(s.summaryPath(), nonEmpty, func() (string, error) {
				if err := need(s.summaryPath()); err != nil {
					return "", err
				}
				msgs, tools := conversation(s.steps[:s.cut])
				out, in, o, err := summarize(c.key, msgs, tools)
				add(model, in, o)
				return out, err
			})
			if err != nil {
				return fmt.Errorf("%s summary: %w", s.tag, err)
			}
		}
		if contains(c.views, "handoff") {
			_, err := cached(s.handoffPath(), nonEmpty, func() (string, error) {
				if err := need(s.handoffPath()); err != nil {
					return "", err
				}
				out, in, o, err := writeHandoff(c.key, s.steps[:s.cut])
				add(model, in, o)
				return out, err
			})
			if err != nil {
				return fmt.Errorf("%s handoff: %w", s.tag, err)
			}
		}
		qText, err := cached(s.questionsPath(), jsonField("questions"), func() (string, error) {
			if err := need(s.questionsPath()); err != nil {
				return "", err
			}
			out, in, o, err := call(c.key, writerModel, writerSystem, writerPrompt2(render(s.steps, 0, s.cut), reusedIDs(s.steps, s.cut)), 8000, nil)
			add(writerModel, in, o)
			return out, err
		})
		if err != nil {
			return fmt.Errorf("%s questions: %w", s.tag, err)
		}
		qs, err := readQuestions([]byte(qText))
		if err != nil {
			return fmt.Errorf("%s questions: %w", s.tag, err)
		}
		jobs, errs := answerJobs(s, c.views, []byte(qText), c.repeats)
		for _, v := range c.views {
			if errs[v] != nil {
				return fmt.Errorf("%s %s: %w", s.tag, v, errs[v])
			}
		}
		for _, j := range jobs {
			aRaw, err := cached(j.answers, jsonField("answers"), func() (string, error) {
				if err := need(j.answers); err != nil {
					return "", err
				}
				out, in, o, err := call(c.key, answerModel, qaSystemNote, answerPrompt(j.text, qs), 8000, nil)
				add(answerModel, in, o)
				return out, err
			})
			if err != nil {
				failures = append(failures, fmt.Sprintf("%s %s r%d answers: %v", s.tag, j.view, j.r, err))
				continue
			}
			var as struct{ Answers []string }
			if err := jsonPart(aRaw, &as); err != nil {
				return fmt.Errorf("%s: %w", j.answers, err)
			}
			vPath := verdictPath(c.root, []byte(qText), []byte(aRaw))
			if _, err := cached(vPath, jsonField("verdicts"), func() (string, error) {
				if err := need(vPath); err != nil {
					return "", err
				}
				out, in, o, err := call(c.key, judgeModel, judgeSystem, judgePrompt(qs, as.Answers), 4000, nil)
				add(judgeModel, in, o)
				return out, err
			}); err != nil {
				failures = append(failures, fmt.Sprintf("%s %s r%d verdicts: %v", s.tag, j.view, j.r, err))
			}
		}
		fmt.Fprintf(os.Stderr, "%s: %d questions, %d answer sets\n", s.tag, len(qs), len(jobs))
	}
	for m, b := range billed {
		fmt.Fprintf(os.Stderr, "billed %s: %d in / %d out\n", m, b[0], b[1])
	}
	res, err := collect(c, c.views)
	if err != nil {
		return err
	}
	fmt.Print(res.markdown(time.Now().UTC()))
	if len(failures) > 0 {
		return fmt.Errorf("%d calls failed and were not cached; rerun score to retry them:\n  %s", len(failures), strings.Join(failures, "\n  "))
	}
	return nil
}

func scoreDryRun(c *config) error {
	missA, missV, est := map[string]int{}, map[string]int{}, map[string]int{}
	estimated := map[string]bool{}
	for _, id := range c.sessions {
		s, err := loadSession(c.root, id)
		if err != nil {
			return err
		}
		views := c.views
		if _, err := os.Stat(s.summaryPath()); err != nil && contains(views, "summary") {
			msgs, _ := conversation(s.steps[:s.cut])
			body, _ := json.Marshal(msgs)
			fmt.Printf("%s: summary missing; compaction ~%d input tokens (estimate) on %s\n", s.tag, len(body)/charsPerTok, model)
			views = without(views, "summary")
		}
		if _, err := os.Stat(s.handoffPath()); err != nil && contains(views, "handoff") {
			msgs, _ := handoffMessages(s.steps[:s.cut])
			body, _ := json.Marshal(msgs)
			fmt.Printf("%s: handoff missing; note ~%d input tokens (estimate) on %s\n", s.tag, len(body)/charsPerTok, model)
			views = without(views, "handoff")
		}
		qRaw, err := os.ReadFile(s.questionsPath())
		if err != nil {
			prompt := writerPrompt2(render(s.steps, 0, s.cut), reusedIDs(s.steps, s.cut))
			fmt.Printf("%s: questions missing; writer ~%d input tokens (estimate) on %s; answers not counted until they exist\n",
				s.tag, int(float64(len(prompt)/charsPerTok)*tokenFudge), writerModel)
			continue
		}
		jobs, errs := answerJobs(s, views, qRaw, c.repeats)
		for v, err := range errs {
			fmt.Printf("%s %s: %v\n", s.tag, v, err)
		}
		for _, j := range jobs {
			aRaw, err := os.ReadFile(j.answers)
			if err == nil {
				if _, err := os.Stat(verdictPath(c.root, qRaw, aRaw)); err != nil {
					missV[j.view]++
				}
				continue
			}
			missA[j.view]++
			missV[j.view]++
			n, ok := tokens(c, j.text)
			if !ok {
				n = int(float64(len(j.text)/charsPerTok) * tokenFudge)
				estimated[j.view] = true
			}
			est[j.view] += n
		}
	}
	fmt.Printf("\n%-9s %14s %14s %18s\n", "view", "answer calls", "judge calls", "answer input tok")
	total := 0
	for _, v := range c.views {
		label := "counted"
		if estimated[v] {
			label = "estimate"
		}
		if missA[v] == 0 {
			label = ""
		}
		total += est[v]
		fmt.Printf("%-9s %14d %14d %9d %-8s\n", v, missA[v], missV[v], est[v], label)
	}
	fmt.Printf("total answer input ~%d tokens on %s (view text only; questions and judging are small)\n", total, answerModel)
	fmt.Println("dry run: no API calls made, nothing written")
	return nil
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func without(xs []string, x string) []string {
	var out []string
	for _, y := range xs {
		if y != x {
			out = append(out, y)
		}
	}
	return out
}

type qref struct {
	tag string
	n   int
	q   question
}

// results holds, per view, each question's verdict and answer on every repeat; "" marks one not in the cache.
type results struct {
	views    []string
	repeats  int
	sessions []string
	qs       []qref
	verdicts map[string][][]string
	answers  map[string][][]string
	missing  int
	total    int
}

func collect(c *config, views []string) (*results, error) {
	res := &results{views: views, repeats: c.repeats, verdicts: map[string][][]string{}, answers: map[string][][]string{}}
	for _, id := range c.sessions {
		s, err := loadSession(c.root, id)
		if err != nil {
			return nil, err
		}
		qRaw, err := os.ReadFile(s.questionsPath())
		if err != nil {
			return nil, fmt.Errorf("%s has no questions; run score first: %w", s.tag, err)
		}
		qs, err := readQuestions(qRaw)
		if err != nil {
			return nil, fmt.Errorf("%s questions: %w", s.tag, err)
		}
		res.sessions = append(res.sessions, s.tag)
		base := len(res.qs)
		for i, q := range qs {
			res.qs = append(res.qs, qref{s.tag, i + 1, q})
			for _, v := range views {
				res.verdicts[v] = append(res.verdicts[v], make([]string, c.repeats))
				res.answers[v] = append(res.answers[v], make([]string, c.repeats))
			}
		}
		jobs, errs := answerJobs(s, views, qRaw, c.repeats)
		for v := range errs {
			res.missing += c.repeats
			res.total += c.repeats
			fmt.Fprintf(os.Stderr, "%s %s: %v\n", s.tag, v, errs[v])
		}
		for _, j := range jobs {
			res.total++
			aRaw, err := os.ReadFile(j.answers)
			if err != nil {
				res.missing++
				continue
			}
			vRaw, err := os.ReadFile(verdictPath(c.root, qRaw, aRaw))
			if err != nil {
				res.missing++
				continue
			}
			var as struct{ Answers []string }
			var vs struct{ Verdicts []string }
			if err := jsonPart(string(aRaw), &as); err != nil {
				return nil, fmt.Errorf("%s: %w", j.answers, err)
			}
			if err := jsonPart(string(vRaw), &vs); err != nil {
				return nil, fmt.Errorf("verdicts for %s: %w", j.answers, err)
			}
			for i := range qs {
				if i < len(as.Answers) {
					res.answers[j.view][base+i][j.r] = as.Answers[i]
				}
				if i < len(vs.Verdicts) {
					if v := strings.ToLower(strings.TrimSpace(vs.Verdicts[i])); rank[v] > 0 || v == "wrong" {
						res.verdicts[j.view][base+i][j.r] = v
					}
				}
			}
		}
	}
	return res, nil
}

// median is the middle verdict by rank over the repeats that have one; with an even count it takes the upper middle.
func median(vs []string) (string, int) {
	var got []string
	for _, v := range vs {
		if v != "" {
			got = append(got, v)
		}
	}
	if len(got) == 0 {
		return "", -1
	}
	sort.Slice(got, func(a, b int) bool { return rank[got[a]] < rank[got[b]] })
	for r, v := range vs {
		if v == got[len(got)/2] {
			return v, r
		}
	}
	return "", -1
}

// signTest is the two-sided exact binomial sign-test p-value for wins against losses, ties dropped.
func signTest(wins, losses int) float64 {
	n := wins + losses
	if n == 0 {
		return 1
	}
	k := min(wins, losses)
	term, tail := 1.0, 0.0
	for i := 0; i < n; i++ {
		term /= 2
	}
	for i := 0; i <= k; i++ {
		tail += term
		term = term * float64(n-i) / float64(i+1)
	}
	return min(1, 2*tail)
}

// bootstrapCI is the percentile 95% interval for the share of true values, resampling the values.
func bootstrapCI(correct []bool) (float64, float64) {
	if len(correct) == 0 {
		return 0, 0
	}
	rng := rand.New(rand.NewSource(bootstrapSeed))
	shares := make([]float64, bootstrapResamples)
	for b := range shares {
		n := 0
		for range correct {
			if correct[rng.Intn(len(correct))] {
				n++
			}
		}
		shares[b] = float64(n) / float64(len(correct))
	}
	sort.Float64s(shares)
	return shares[bootstrapResamples*25/1000], shares[bootstrapResamples*975/1000-1]
}

func (res *results) markdown(at time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# compactprobe results %s\n\n", at.Format(time.RFC3339))
	fmt.Fprintf(&b, "Sessions: %s. %d questions, %d repeat(s) per view, median verdict.\n", strings.Join(res.sessions, ", "), len(res.qs), res.repeats)
	if res.missing > 0 {
		fmt.Fprintf(&b, "\n**Incomplete:** %d of %d answer sets are not in the cache; figures below cover only what is. Run `score`.\n", res.missing, res.total)
	}
	meds := map[string][]string{}
	for _, v := range res.views {
		for _, vs := range res.verdicts[v] {
			m, _ := median(vs)
			meds[v] = append(meds[v], m)
		}
	}
	fmt.Fprintf(&b, "\n## Median verdict per question\n\n| view | correct | partial | unknown | wrong | correct per repeat | correct share (95%% CI) | questions |\n|---|---|---|---|---|---|---|---|\n")
	for _, v := range res.views {
		counts := map[string]int{}
		var hits []bool
		for _, m := range meds[v] {
			if m != "" {
				counts[m]++
				hits = append(hits, m == "correct")
			}
		}
		var runs []string
		for r := 0; r < res.repeats; r++ {
			n := 0
			for _, vs := range res.verdicts[v] {
				if vs[r] == "correct" {
					n++
				}
			}
			runs = append(runs, fmt.Sprint(n))
		}
		share := "–"
		if len(hits) > 0 {
			lo, hi := bootstrapCI(hits)
			share = fmt.Sprintf("%.0f%% (%.0f–%.0f%%)", 100*float64(counts["correct"])/float64(len(hits)), 100*lo, 100*hi)
		}
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %s | %s | %d |\n", v, counts["correct"], counts["partial"], counts["unknown"], counts["wrong"],
			strings.Join(runs, "/"), share, len(hits))
	}
	fmt.Fprintf(&b, "\nIntervals: percentile bootstrap, %d resamples of questions, seed %d.\n", bootstrapResamples, bootstrapSeed)

	fmt.Fprintf(&b, "\n## Correct by category (median verdict)\n\n| category |")
	for _, v := range res.views {
		fmt.Fprintf(&b, " %s |", v)
	}
	b.WriteString("\n|---|" + strings.Repeat("---|", len(res.views)) + "\n")
	for _, cat := range distinctCategories {
		fmt.Fprintf(&b, "| %s |", cat)
		for _, v := range res.views {
			n, of := 0, 0
			for i, q := range res.qs {
				if q.q.Category != cat || meds[v][i] == "" {
					continue
				}
				of++
				if meds[v][i] == "correct" {
					n++
				}
			}
			fmt.Fprintf(&b, " %d/%d |", n, of)
		}
		b.WriteString("\n")
	}

	pairs := 0
	fmt.Fprintf(&b, "\n## Paired comparison (median verdict per question, wrong < unknown < partial < correct)\n\n| A | B | A better | B better | tied | sign-test p |\n|---|---|---|---|---|---|\n")
	for i, a := range res.views {
		for _, bv := range res.views[i+1:] {
			w, l, t := 0, 0, 0
			for k := range res.qs {
				ma, mb := meds[a][k], meds[bv][k]
				switch {
				case ma == "" || mb == "":
				case rank[ma] > rank[mb]:
					w++
				case rank[ma] < rank[mb]:
					l++
				default:
					t++
				}
			}
			pairs++
			fmt.Fprintf(&b, "| %s | %s | %d | %d | %d | %.4g |\n", a, bv, w, l, t, signTest(w, l))
		}
	}
	fmt.Fprintf(&b, "\np: two-sided exact sign test on questions where the medians differ, not corrected for the %d comparisons above.\n", pairs)
	return b.String()
}

func reportCmd(c *config) error {
	res, err := collect(c, c.views)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	md := res.markdown(now)
	fmt.Print(md)
	if c.dryRun {
		return nil
	}
	path := filepath.Join(c.root, "reports", now.Format("20060102T150405Z")+".md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(md), 0o644); err != nil {
		return err
	}
	fmt.Println("\nsaved", path)
	return nil
}

func diffCmd(c *config, a, b string) error {
	for _, v := range []string{a, b} {
		if registry[v] == nil {
			return fmt.Errorf("unknown view %q", v)
		}
	}
	res, err := collect(c, []string{a, b})
	if err != nil {
		return err
	}
	if res.missing > 0 {
		fmt.Printf("incomplete: %d of %d answer sets are not in the cache\n\n", res.missing, res.total)
	}
	compared, aBetter, bBetter := 0, 0, 0
	for k, q := range res.qs {
		ma, ra := median(res.verdicts[a][k])
		mb, rb := median(res.verdicts[b][k])
		if ma == "" || mb == "" {
			continue
		}
		compared++
		if ma == mb {
			continue
		}
		if rank[ma] > rank[mb] {
			aBetter++
		} else {
			bBetter++
		}
		fmt.Printf("## %s Q%d [%s]\nQ: %s\nReference: %s\n%s (median %s): %s\n%s (median %s): %s\n\n",
			q.tag, q.n, q.q.Category, q.q.Question, q.q.Answer, a, ma, res.answers[a][k][ra], b, mb, res.answers[b][k][rb])
	}
	fmt.Printf("%d of %d compared questions differ: %s better on %d, %s better on %d (sign-test p %.4g)\n",
		aBetter+bBetter, compared, a, aBetter, b, bBetter, signTest(aBetter, bBetter))
	return nil
}
