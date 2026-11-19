package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/alexbieg/alux/internal/records"
)

// embedThresholds are the cosines at or above which a newer sentence counts as saying the same thing.
var embedThresholds = []int{55, 60, 65, 70, 75, 80, 85}

func init() {
	for _, t := range embedThresholds {
		thr := float32(t) / 100
		name := fmt.Sprintf("tightemb%d", t)
		registry[name] = func(s *session) (string, error) {
			vecs, err := sessionVectors(s)
			if err != nil {
				return "", err
			}
			j := &embedJudge{vecs: vecs, thr: thr}
			return reverseMMRJudged(s.steps, s.cut, true, j, func(st []step, cut int, reply func([]step, int, int) string) string {
				return collapse(st, cut, false, true, true, reply)
			}), nil
		}
		viewNames = append(viewNames, name)
	}
	for _, t := range centeredThresholds {
		thr := float32(t) / 100
		name := fmt.Sprintf("tightembc%d", t)
		registry[name] = func(s *session) (string, error) {
			vecs, err := sessionVectors(s)
			if err != nil {
				return "", err
			}
			j := &embedJudge{vecs: centered(vecs), thr: thr}
			return reverseMMRJudged(s.steps, s.cut, true, j, func(st []step, cut int, reply func([]step, int, int) string) string {
				return collapse(st, cut, false, true, true, reply)
			}), nil
		}
		viewNames = append(viewNames, name)
	}
}

// centeredThresholds apply after centering, where restatements score about 0.58-0.69 and changed facts 0.14-0.24.
var centeredThresholds = []int{35, 40, 45, 50, 55}

// centered subtracts the session's mean sentence vector and renormalizes, removing the topic every sentence of
// the session shares so that cosine reflects what a sentence says rather than what the session is about.
func centered(vecs map[string][]float32) map[string][]float32 {
	var mean []float64
	n := 0
	for _, v := range vecs {
		if v == nil {
			continue
		}
		if mean == nil {
			mean = make([]float64, len(v))
		}
		for i, x := range v {
			mean[i] += float64(x)
		}
		n++
	}
	out := make(map[string][]float32, len(vecs))
	for k, v := range vecs {
		if v == nil {
			continue
		}
		c := make([]float32, len(v))
		var norm float64
		for i, x := range v {
			d := float64(x) - mean[i]/float64(n)
			c[i] = float32(d)
			norm += d * d
		}
		if norm > 0 {
			inv := float32(1 / math.Sqrt(norm))
			for i := range c {
				c[i] *= inv
			}
		}
		out[k] = c
	}
	return out
}

// units splits text the way reverse MMR walks it: lines, a bold lead set aside, then sentences.
func units(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if m := boldLeadRe.FindStringSubmatch(l); m != nil {
			l = m[2]
		}
		for _, s := range sentences(l) {
			if strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	}
	return out
}

// embedJudge drops a sentence whose closest newer sentence has cosine at least thr.
type embedJudge struct {
	vecs map[string][]float32
	thr  float32
	seen [][]float32
}

func (e *embedJudge) see(text string) {
	for _, u := range units(text) {
		if v := e.vecs[u]; v != nil {
			e.seen = append(e.seen, v)
		}
	}
}

func (e *embedJudge) novel(s string) bool {
	v := e.vecs[strings.TrimSpace(s)]
	if v == nil {
		return true
	}
	for _, w := range e.seen {
		var d float32
		for k := range v {
			d += v[k] * w[k]
		}
		if d >= e.thr {
			return false
		}
	}
	return true
}

// sessionVectors embeds every sentence of the session's prose before the cut, reading and extending a
// per-session cache so a view renders the same text on every run.
func sessionVectors(s *session) (map[string][]float32, error) {
	path := filepath.Join(s.root, "cache", "embed", s.tag+".bin")
	cache := readVectors(path)
	need := map[string]bool{}
	for i := 0; i < s.cut; i++ {
		if k := s.steps[i].ev.Kind; k == "user" || k == "text" {
			for _, u := range units(s.steps[i].ev.Text) {
				if _, ok := cache[vecKey(u)]; !ok {
					need[u] = true
				}
			}
		}
	}
	if len(need) > 0 {
		emb := records.EmbedderFromEnv()
		if emb == nil {
			return nil, fmt.Errorf("embedding is off (ALUX_RECORDS_EMBED)")
		}
		var todo []string
		for u := range need {
			todo = append(todo, u)
		}
		f, err := openAppend(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		for k := 0; k < len(todo); k += 32 {
			batch := todo[k:min(k+32, len(todo))]
			titles := make([]string, len(batch))
			for i := range titles {
				titles[i] = "none"
			}
			vs, err := emb.Documents(context.Background(), titles, batch)
			if err != nil {
				return nil, err
			}
			for i, v := range vs {
				key := vecKey(batch[i])
				cache[key] = v
				if err := writeVector(f, key, v); err != nil {
					return nil, err
				}
			}
		}
	}
	out := map[string][]float32{}
	for i := 0; i < s.cut; i++ {
		if k := s.steps[i].ev.Kind; k == "user" || k == "text" {
			for _, u := range units(s.steps[i].ev.Text) {
				out[u] = cache[vecKey(u)]
			}
		}
	}
	return out, nil
}

func vecKey(s string) [16]byte {
	h := sha256.Sum256([]byte(s))
	var k [16]byte
	copy(k[:], h[:])
	return k
}

func openAppend(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
}

// The cache file is a run of records: 16-byte key, uint32 dimension count, then that many float32s.
func writeVector(f *os.File, key [16]byte, v []float32) error {
	b := make([]byte, 20+4*len(v))
	copy(b, key[:])
	binary.LittleEndian.PutUint32(b[16:], uint32(len(v)))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[20+4*i:], math.Float32bits(x))
	}
	_, err := f.Write(b)
	return err
}

func readVectors(path string) map[[16]byte][]float32 {
	m := map[[16]byte][]float32{}
	b, err := os.ReadFile(path)
	if err != nil {
		return m
	}
	for len(b) >= 20 {
		var k [16]byte
		copy(k[:], b)
		n := int(binary.LittleEndian.Uint32(b[16:]))
		if len(b) < 20+4*n {
			break
		}
		v := make([]float32, n)
		for i := range v {
			v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[20+4*i:]))
		}
		m[k] = v
		b = b[20+4*n:]
	}
	return m
}
