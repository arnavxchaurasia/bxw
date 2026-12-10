package promptcache

import (
	"path/filepath"
	"testing"
	"time"
)

func TestNormalizeAndSimilarity(t *testing.T) {
	n1 := NormalizeGoal("Please can you just open the YouTube page?")
	n2 := NormalizeGoal("open youtube page")
	if n1 != "open youtube page" {
		t.Fatalf("unexpected normalization: %q", n1)
	}
	if sim := Similarity(n1, n2); sim != 1.0 {
		t.Fatalf("expected 1.0 similarity, got %v", sim)
	}

	sim := Similarity("find ai internships in bangalore", "find ai internship in bangalore")
	if sim < 0.82 {
		t.Fatalf("expected high similarity for paraphrase, got %v", sim)
	}
}

func TestTTLExpiryAndActionVerbBypass(t *testing.T) {
	c := New(filepath.Join(t.TempDir(), "prompt_cache.json"))

	// Mutating goal: "qa" must NOT be returned, "plan" MUST be returned.
	c.Put("apply to ai internship on internshala", "https://internshala.com", "qa", "Applied!")
	if _, ok := c.Lookup("apply to ai internship on internshala", "https://internshala.com"); ok {
		t.Fatal("expected mutating goal to bypass qa cache hit")
	}

	c.Put("apply to ai internship on internshala", "https://internshala.com", "plan", "1. list_tabs 2. snapshot 3. fill")
	hit, ok := c.Lookup("apply to ai internship on internshala", "https://internshala.com")
	if !ok || hit.Kind != "plan" {
		t.Fatalf("expected plan hit for mutating goal, got ok=%v hit=%+v", ok, hit)
	}

	// Dynamic page query ("summarize") also bypasses stale "qa" cache.
	c.Put("summarize this page", "https://example.com", "qa", "Old summary")
	if _, ok := c.Lookup("summarize this page", "https://example.com"); ok {
		t.Fatal("expected dynamic page query to bypass qa cache hit")
	}

	// Non-mutating static QA goal: works within TTL, expires after TTL.
	c.Put("how many continents are there", "https://example.com", "qa", "7")
	qaHit, ok := c.Lookup("how many continents are there", "https://example.com")
	if !ok || qaHit.Answer != "7" {
		t.Fatalf("expected qa hit, got ok=%v hit=%+v", ok, qaHit)
	}

	c.mu.Lock()
	for i := range c.entries {
		if c.entries[i].Kind == "qa" {
			c.entries[i].CreatedAt = time.Now().Add(-15 * time.Minute)
		}
	}
	c.mu.Unlock()

	if _, ok := c.Lookup("how many continents are there", "https://example.com"); ok {
		t.Fatal("expected expired qa entry not to be returned")
	}
}
