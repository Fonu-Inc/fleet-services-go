package identity

import (
	"context"
	"testing"
	"time"
)

func cachedClient() *AccessClient {
	c := NewAccessClient("http://auth", nil)
	c.cache["u1"] = cachedAccess{lookup: AccessFound, at: time.Now()}
	c.cache["u2"] = cachedAccess{lookup: AccessFound, at: time.Now()}
	return c
}

func TestAUserChangeDropsOnlyThatUser(t *testing.T) {
	c := cachedClient()
	c.Changed(map[string]any{"userId": "u1"})
	if _, ok := c.cache["u1"]; ok {
		t.Fatal("u1 must be dropped")
	}
	if _, ok := c.cache["u2"]; !ok {
		t.Fatal("u2 must stay")
	}
}

func TestAnAllChangeDropsEveryUser(t *testing.T) {
	c := cachedClient()
	c.Changed(map[string]any{"all": true})
	if len(c.cache) != 0 {
		t.Fatalf("expected an empty cache, got %d", len(c.cache))
	}
}

func TestAStaleAnswerOnlyOutlivesAnAuthOutageForTheGrace(t *testing.T) {
	c := NewAccessClient("http://auth", nil)
	suspendedLongAgo := accessCacheTTL + accessStaleGrace + time.Second
	for age, want := range map[time.Duration]AccessLookup{
		accessCacheTTL + time.Second: AccessFound,
		suspendedLongAgo:             AccessUnavailable,
	} {
		c.cache["u1"] = cachedAccess{access: Access{Active: true}, lookup: AccessFound, at: time.Now().Add(-age)}
		if _, got := c.Get(context.Background(), "u1"); got != want {
			t.Fatalf("answer %s old: got %v, want %v", age, got, want)
		}
	}
	if _, got := c.Get(context.Background(), "nobody-cached"); got != AccessUnavailable {
		t.Fatalf("nothing cached: got %v, want AccessUnavailable", got)
	}
}
