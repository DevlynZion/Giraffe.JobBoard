package markdown

import (
	"crypto/sha256"
	"fmt"
	"html/template"
	"sync"
	"testing"
)

func keyOf(s string) cacheKey {
	return sha256.Sum256([]byte(s))
}

func TestLRUCacheEvictsLeastRecentlyUsed(t *testing.T) {
	c := newLRUCache(2)
	c.add(keyOf("a"), "A")
	c.add(keyOf("b"), "B")
	if _, ok := c.get(keyOf("a")); !ok {
		t.Fatal("a missing")
	}
	c.add(keyOf("c"), "C")
	if _, ok := c.get(keyOf("b")); ok {
		t.Fatal("b should have been evicted")
	}
	for _, k := range []string{"a", "c"} {
		if _, ok := c.get(keyOf(k)); !ok {
			t.Fatalf("%s missing", k)
		}
	}
	if c.len() != 2 {
		t.Fatalf("len = %d, want 2", c.len())
	}
}

func TestLRUCacheReplacesExistingKey(t *testing.T) {
	c := newLRUCache(2)
	c.add(keyOf("a"), "A1")
	c.add(keyOf("a"), "A2")
	if v, _ := c.get(keyOf("a")); v != "A2" {
		t.Fatalf("got %q, want A2", v)
	}
	if c.len() != 1 {
		t.Fatalf("len = %d, want 1", c.len())
	}
}

func TestLRUCacheWithZeroCapacityStoresNothing(t *testing.T) {
	c := newLRUCache(0)
	c.add(keyOf("a"), "A")
	if _, ok := c.get(keyOf("a")); ok || c.len() != 0 {
		t.Fatal("zero-capacity cache stored an entry")
	}
}

func TestRendererCachesBySourceHash(t *testing.T) {
	r := NewRenderer(3)
	src := "**cached**"
	first := r.Render(src)
	if r.cache.len() != 1 {
		t.Fatalf("len = %d, want 1", r.cache.len())
	}
	cached, ok := r.cache.get(sha256.Sum256([]byte(src)))
	if !ok || cached != first {
		t.Fatalf("cache entry = %q, %v; want %q", cached, ok, first)
	}
	if second := r.Render(src); second != first || r.cache.len() != 1 {
		t.Fatalf("second render %q, len %d", second, r.cache.len())
	}
}

func TestRendererServesCachedValue(t *testing.T) {
	r := NewRenderer(3)
	src := "plain"
	r.cache.add(sha256.Sum256([]byte(src)), template.HTML("from cache"))
	if got := r.Render(src); got != "from cache" {
		t.Fatalf("got %q, want the cached value", got)
	}
}

func TestRendererCacheSizeIsBounded(t *testing.T) {
	r := NewRenderer(5)
	for i := range 20 {
		r.Render(fmt.Sprintf("item %d", i))
	}
	if r.cache.len() != 5 {
		t.Fatalf("len = %d, want 5", r.cache.len())
	}
}

func TestDefaultRendererCacheSize(t *testing.T) {
	if DefaultCacheSize != 1000 || defaultRenderer.cache.capacity != DefaultCacheSize {
		t.Fatalf("default cache size = %d, capacity %d", DefaultCacheSize, defaultRenderer.cache.capacity)
	}
}

func TestRendererIsSafeForConcurrentUse(t *testing.T) {
	r := NewRenderer(4)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 50 {
				src := fmt.Sprintf("[l%d](https://e.example/%d)", (i+j)%8, j%3)
				if out := r.Render(src); out == "" {
					t.Error("empty output")
				}
			}
		}()
	}
	wg.Wait()
	if r.cache.len() > 4 {
		t.Fatalf("len = %d, want at most 4", r.cache.len())
	}
}
