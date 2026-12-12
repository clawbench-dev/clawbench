package model

import "testing"

func TestMarketsConfigKind(t *testing.T) {
	m := MarketsConfig{
		MCP:    MarketKindConfig{Sources: []MarketSource{{ID: "m1"}}},
		Skills: MarketKindConfig{Sources: []MarketSource{{ID: "s1"}}},
		Apps:   MarketKindConfig{Sources: []MarketSource{{ID: "a1"}}},
	}
	if got := m.Kind("mcp").Sources; len(got) != 1 || got[0].ID != "m1" {
		t.Fatalf("mcp = %+v", got)
	}
	if got := m.Kind("skills").Sources; len(got) != 1 || got[0].ID != "s1" {
		t.Fatalf("skills = %+v", got)
	}
	if got := m.Kind("apps").Sources; len(got) != 1 || got[0].ID != "a1" {
		t.Fatalf("apps = %+v", got)
	}
	if got := m.Kind("bogus"); len(got.Sources) != 0 || len(got.Disabled) != 0 {
		t.Fatalf("unknown kind must be empty, got %+v", got)
	}
}

func TestMarketsConfigWithKind(t *testing.T) {
	m := MarketsConfig{}
	repl := MarketKindConfig{Disabled: []string{"official"}}
	for _, kind := range []string{"mcp", "skills", "apps"} {
		got := m.WithKind(kind, repl)
		if kc := got.Kind(kind); len(kc.Disabled) != 1 || kc.Disabled[0] != "official" {
			t.Fatalf("WithKind(%q) = %+v", kind, kc)
		}
		// Other kinds are untouched.
		for _, other := range []string{"mcp", "skills", "apps"} {
			if other != kind && len(got.Kind(other).Disabled) != 0 {
				t.Fatalf("WithKind(%q) changed %q", kind, other)
			}
		}
	}
	// An unknown kind leaves the config unchanged.
	got := m.WithKind("bogus", repl)
	if len(got.Kind("mcp").Disabled) != 0 || len(got.Kind("skills").Disabled) != 0 || len(got.Kind("apps").Disabled) != 0 {
		t.Fatalf("unknown kind changed the config: %+v", got)
	}
}

func TestIsMarketSourceDisabled(t *testing.T) {
	kc := MarketKindConfig{Disabled: []string{"official", "other"}}
	if !kc.IsMarketSourceDisabled("official") || !kc.IsMarketSourceDisabled("other") {
		t.Fatal("disabled ids must be reported")
	}
	if kc.IsMarketSourceDisabled("enabled-one") {
		t.Fatal("an id not in the list is enabled")
	}
	if (MarketKindConfig{}).IsMarketSourceDisabled("official") {
		t.Fatal("an empty config disables nothing")
	}
}
