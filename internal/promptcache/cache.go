// Package promptcache provides a thread-safe, LRU-bounded semantic goal and
// plan cache stored at <DataRoot>/prompt_cache.json.
package promptcache

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"bxw/internal/osport"
)

const (
	maxEntries = 200
	qaTTL      = 10 * time.Minute
	planTTL    = 24 * time.Hour
	minSim     = 0.82
)

// Entry represents a cached QA answer or plan hint for a normalized goal.
type Entry struct {
	Key       string    `json:"key"`
	Origin    string    `json:"origin"`
	RawGoal   string    `json:"raw_goal"`
	Kind      string    `json:"kind"` // "qa" or "plan"
	Answer    string    `json:"answer"`
	CreatedAt time.Time `json:"created_at"`
}

// Cache manages semantic goal/plan entries on disk with LRU eviction.
type Cache struct {
	mu      sync.Mutex
	path    string
	entries []Entry // oldest -> newest (LRU order)
}

var (
	defaultCache *Cache
	cacheOnce    sync.Once
)

// Default returns the singleton prompt cache backed by <DataRoot>/prompt_cache.json.
func Default() *Cache {
	cacheOnce.Do(func() {
		defaultCache = New(filepath.Join(osport.Current().DataRoot(), "prompt_cache.json"))
	})
	return defaultCache
}

// New creates a Cache backed by path.
func New(path string) *Cache {
	c := &Cache{path: path}
	c.load()
	return c
}

var fillerWords = map[string]bool{
	"please": true,
	"can":    true,
	"you":    true,
	"just":   true,
	"the":    true,
	"a":      true,
	"an":     true,
}

var mutatingKeywords = []string{
	"open", "click", "play", "fill", "submit", "upload",
	"delete", "buy", "apply", "search", "find", "navigate", "go to",
	"summarize", "what", "check", "list", "filter", "inspect",
	"scroll", "close", "tabs", "status", "explain", "read", "extract",
}

// NormalizeGoal lowercases s, strips punctuation, collapses whitespace, and
// drops common filler words.
func NormalizeGoal(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	words := strings.Fields(b.String())
	kept := make([]string, 0, len(words))
	for _, w := range words {
		if !fillerWords[w] {
			kept = append(kept, w)
		}
	}
	return strings.Join(kept, " ")
}

// Similarity computes a combined word-Jaccard and character-trigram cosine
// similarity in [0.0, 1.0].
func Similarity(a, b string) float64 {
	na := NormalizeGoal(a)
	nb := NormalizeGoal(b)
	if na == "" && nb == "" {
		return 1.0
	}
	if na == "" || nb == "" {
		return 0.0
	}
	if na == nb {
		return 1.0
	}
	j := wordJaccard(na, nb)
	t := trigramCosine(na, nb)
	return 0.35*j + 0.65*t
}

func wordJaccard(a, b string) float64 {
	wa := strings.Fields(a)
	wb := strings.Fields(b)
	setA := make(map[string]bool, len(wa))
	for _, w := range wa {
		setA[w] = true
	}
	setB := make(map[string]bool, len(wb))
	for _, w := range wb {
		setB[w] = true
	}
	inter := 0
	for w := range setA {
		if setB[w] {
			inter++
		}
	}
	union := len(setA) + len(setB) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func trigramCosine(a, b string) float64 {
	ta := trigrams(a)
	tb := trigrams(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	var dot, normA, normB float64
	for k, va := range ta {
		normA += float64(va * va)
		if vb, ok := tb[k]; ok {
			dot += float64(va * vb)
		}
	}
	for _, vb := range tb {
		normB += float64(vb * vb)
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

func trigrams(s string) map[string]int {
	r := []rune("  " + s + "  ")
	out := make(map[string]int, len(r))
	for i := 0; i+3 <= len(r); i++ {
		out[string(r[i:i+3])]++
	}
	return out
}

func isMutatingOrLongTask(goal string) bool {
	lower := strings.ToLower(goal)
	for _, kw := range mutatingKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func isExpired(e Entry, now time.Time) bool {
	ttl := qaTTL
	if e.Kind == "plan" {
		ttl = planTTL
	}
	return now.Sub(e.CreatedAt) > ttl
}

// Lookup searches for a valid cached entry matching goal and origin (or "*").
// Mutating/long-task goals never return "qa" hits.
func (c *Cache) Lookup(goal, origin string) (Entry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	norm := NormalizeGoal(goal)
	if norm == "" {
		return Entry{}, false
	}
	if origin == "" {
		origin = "*"
	}
	now := time.Now()
	skipQA := isMutatingOrLongTask(goal)

	// Prune expired entries
	alive := c.entries[:0]
	for _, e := range c.entries {
		if !isExpired(e, now) {
			alive = append(alive, e)
		}
	}
	c.entries = alive

	bestIdx := -1
	bestScore := 0.0
	for i := len(c.entries) - 1; i >= 0; i-- {
		e := c.entries[i]
		if e.Origin != origin {
			continue
		}
		if skipQA && e.Kind == "qa" {
			continue
		}
		if e.Key == norm {
			bestIdx = i
			bestScore = 1.0
			break
		}
		sim := Similarity(norm, e.Key)
		if sim >= minSim && sim > bestScore {
			bestIdx = i
			bestScore = sim
		}
	}
	if bestIdx < 0 {
		return Entry{}, false
	}

	hit := c.entries[bestIdx]
	// Promote to most-recently-used
	c.entries = append(c.entries[:bestIdx], c.entries[bestIdx+1:]...)
	c.entries = append(c.entries, hit)
	return hit, true
}

// Put stores or updates an entry and persists to disk.
func (c *Cache) Put(goal, origin, kind, answer string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	norm := NormalizeGoal(goal)
	if norm == "" || strings.TrimSpace(answer) == "" {
		return
	}
	if origin == "" {
		origin = "*"
	}
	if kind != "plan" {
		kind = "qa"
	}

	entry := Entry{
		Key:       norm,
		Origin:    origin,
		RawGoal:   goal,
		Kind:      kind,
		Answer:    answer,
		CreatedAt: time.Now(),
	}

	filtered := c.entries[:0]
	for _, e := range c.entries {
		if e.Key == norm && e.Origin == origin && e.Kind == kind {
			continue
		}
		filtered = append(filtered, e)
	}
	c.entries = append(filtered, entry)
	if len(c.entries) > maxEntries {
		c.entries = c.entries[len(c.entries)-maxEntries:]
	}
	c.saveLocked()
}

func (c *Cache) load() {
	data, err := os.ReadFile(c.path)
	if err != nil {
		return
	}
	var entries []Entry
	if json.Unmarshal(data, &entries) == nil {
		c.entries = entries
	}
}

func (c *Cache) saveLocked() {
	if c.path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(c.path), 0o755)
	if data, err := json.MarshalIndent(c.entries, "", "  "); err == nil {
		_ = os.WriteFile(c.path, data, 0o644)
	}
}
