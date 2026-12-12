package identity

import (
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
