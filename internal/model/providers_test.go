package model

import (
	"reflect"
	"testing"
)

func TestValidProtocol(t *testing.T) {
	cases := []struct {
		protocol string
		want     bool
	}{
		{ProviderProtocolAnthropic, true},
		{ProviderProtocolOpenAI, true},
		{ProviderProtocolGemini, true},
		{"", false},
		{"cohere", false},
		{"Anthropic", false}, // callers normalize before validating
	}
	for _, tc := range cases {
		if got := ValidProtocol(tc.protocol); got != tc.want {
			t.Errorf("ValidProtocol(%q) = %v, want %v", tc.protocol, got, tc.want)
		}
	}
}

func TestValidAuthMode(t *testing.T) {
	cases := []struct {
		mode string
		want bool
	}{
		{ProviderAuthAuto, true},
		{ProviderAuthAPIKey, true},
		{ProviderAuthBearer, true},
		{"", false},
		{"oauth", false},
	}
	for _, tc := range cases {
		if got := ValidAuthMode(tc.mode); got != tc.want {
			t.Errorf("ValidAuthMode(%q) = %v, want %v", tc.mode, got, tc.want)
		}
	}
}

func TestValidWireAPI(t *testing.T) {
	cases := []struct {
		api  string
		want bool
	}{
		{ProviderWireResponses, true},
		{ProviderWireChat, true},
		{"", false},
		{"grpc", false},
	}
	for _, tc := range cases {
		if got := ValidWireAPI(tc.api); got != tc.want {
			t.Errorf("ValidWireAPI(%q) = %v, want %v", tc.api, got, tc.want)
		}
	}
}

// A default outside the curated list is replaced rather than stored: an agent
// inheriting it would ask the endpoint for a model it does not serve.
func TestProviderNormalized_CorrectsDefaultModel(t *testing.T) {
	p := Provider{
		Name:         "  GW  ",
		Protocol:     " OpenAI ",
		BaseURL:      " https://gw.example/v1 ",
		APIKey:       "  sk-1 ",
		AuthMode:     " BEARER ",
		PresetID:     " gw ",
		Models:       []string{"m1", "m2"},
		DefaultModel: "nope",
		WireAPI:      " CHAT ",
	}.Normalized()

	if p.Name != "GW" || p.Protocol != ProviderProtocolOpenAI || p.BaseURL != "https://gw.example/v1" {
		t.Fatalf("trimming/normalizing failed: %+v", p)
	}
	if p.APIKey != "sk-1" || p.AuthMode != ProviderAuthBearer || p.PresetID != "gw" {
		t.Fatalf("secret/auth normalization failed: %+v", p)
	}
	if p.WireAPI != ProviderWireChat {
		t.Fatalf("wire api = %q", p.WireAPI)
	}
	if p.DefaultModel != "m1" {
		t.Fatalf("default = %q, want the first curated model", p.DefaultModel)
	}

	// No curated list means no default at all (it would be a model the
	// endpoint was never asked about).
	empty := Provider{Models: nil, DefaultModel: "stale"}.Normalized()
	if empty.DefaultModel != "" {
		t.Fatalf("default = %q, want empty without a curated list", empty.DefaultModel)
	}
	if empty.AuthMode != ProviderAuthAuto || empty.WireAPI != ProviderWireResponses {
		t.Fatalf("unset optional fields must resolve to their defaults: %+v", empty)
	}
}

func TestNormalizeModelIDs(t *testing.T) {
	got := normalizeModelIDs([]string{" a ", "", "b", "a", "  "})
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("normalizeModelIDs = %v, want [a b]", got)
	}
	if normalizeModelIDs(nil) != nil {
		t.Fatal("an empty list must stay nil")
	}
}

// ReplaceProviders is the snapshot every spawn path reads, so it has to be
// defensive: nil entries dropped, every row normalized, and a stable order that
// does not depend on the input order.
func TestReplaceProviders_NormalizesAndOrdersSnapshot(t *testing.T) {
	t.Cleanup(func() { ReplaceProviders(nil) })

	ReplaceProviders([]*Provider{
		{ID: 3, Name: "beta", Protocol: ProviderProtocolOpenAI},
		nil,
		{ID: 2, Name: "Alpha", Protocol: ProviderProtocolAnthropic},
		{ID: 1, Name: "Alpha", Protocol: ProviderProtocolAnthropic},
	})

	got := ListProviders()
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3 (the nil entry must be dropped)", len(got))
	}
	// Same name: the id breaks the tie, so the order is deterministic.
	wantOrder := []int64{1, 2, 3}
	for i, p := range got {
		if p.ID != wantOrder[i] {
			t.Fatalf("order = %v, want %v", idsOf(got), wantOrder)
		}
	}
	if got[0].AuthMode != ProviderAuthAuto || got[0].WireAPI != ProviderWireResponses {
		t.Fatalf("rows must be stored normalized: %+v", got[0])
	}
	if GetProvider(2) == nil {
		t.Fatal("the by-id index must contain every row")
	}
}

// ListProviders hands out a copy of the slice: a caller appending to it must not
// corrupt the snapshot (the next reader would see a truncated or grown list).
func TestListProviders_ReturnsIndependentSlice(t *testing.T) {
	t.Cleanup(func() { ReplaceProviders(nil) })
	ReplaceProviders([]*Provider{{ID: 1, Name: "only", Protocol: ProviderProtocolOpenAI}})

	first := ListProviders()
	first[0] = nil
	// Appending to the returned slice must not reach the snapshot either.
	first = append(first, &Provider{ID: 99, Name: "ghost"})
	if len(first) != 2 {
		t.Fatalf("appending to the returned slice must grow it, got %d rows", len(first))
	}

	second := ListProviders()
	if len(second) != 1 || second[0] == nil || second[0].ID != 1 {
		t.Fatalf("snapshot was mutated through the returned slice: %+v", second)
	}
}

func TestGetProvider_RejectsNonPositiveID(t *testing.T) {
	t.Cleanup(func() { ReplaceProviders(nil) })
	ReplaceProviders([]*Provider{{ID: 1, Name: "a", Protocol: ProviderProtocolOpenAI}})

	// 0 is the "no provider" sentinel on agents; it must never resolve to a row.
	if GetProvider(0) != nil {
		t.Fatal("id 0 must not resolve")
	}
	if GetProvider(-1) != nil {
		t.Fatal("a negative id must not resolve")
	}
}

// AgentProvider re-reads the agent every call: a refresh replaces agents
// wholesale, so a cached *Agent would keep a stale binding.
func TestAgentProvider_FollowsLiveAgentBinding(t *testing.T) {
	t.Cleanup(func() {
		ReplaceProviders(nil)
		ReplaceAgents(nil, nil)
	})
	ReplaceProviders([]*Provider{
		{ID: 1, Name: "one", Protocol: ProviderProtocolOpenAI, APIKey: "k"},
		{ID: 2, Name: "two", Protocol: ProviderProtocolOpenAI, APIKey: "k"},
	})

	pid := int64(1)
	ReplaceAgents(
		map[string]*Agent{"a": {ID: "a", Backend: "claude", ProviderID: &pid}},
		[]*Agent{{ID: "a", Backend: "claude", ProviderID: &pid}},
	)
	if p := AgentProvider("a"); p == nil || p.ID != 1 {
		t.Fatalf("AgentProvider = %+v, want provider 1", p)
	}

	// Rebinding the agent (a new snapshot) must be visible immediately.
	pid2 := int64(2)
	ReplaceAgents(
		map[string]*Agent{"a": {ID: "a", Backend: "claude", ProviderID: &pid2}},
		[]*Agent{{ID: "a", Backend: "claude", ProviderID: &pid2}},
	)
	if p := AgentProvider("a"); p == nil || p.ID != 2 {
		t.Fatalf("AgentProvider = %+v, want provider 2 after the rebind", p)
	}

	if AgentProvider("missing") != nil {
		t.Fatal("an unknown agent has no provider")
	}
}

func idsOf(list []*Provider) []int64 {
	out := make([]int64, 0, len(list))
	for _, p := range list {
		out = append(out, p.ID)
	}
	return out
}

// The curated model list and the pinned model are rendered into the inline
// config content for backends that validate ids against their own catalog
// (issue #651), so changing either must force a respawn — otherwise the live
// process keeps the old declared set until the user restarts the server.
func TestProviderEnvVersion_ChangesWithDeclaredModels(t *testing.T) {
	ReplaceProviders([]*Provider{{
		ID: 1, Name: "A", Protocol: ProviderProtocolOpenAI,
		BaseURL: "https://a", APIKey: "k1", AuthMode: ProviderAuthAuto,
		Models: []string{"m1"},
	}})
	pid := int64(1)
	agent := &Agent{ID: "declared-models-agent", Backend: "opencode", ProviderID: &pid}
	ReplaceAgents(map[string]*Agent{agent.ID: agent}, []*Agent{agent})
	t.Cleanup(func() {
		ReplaceProviders(nil)
		ReplaceAgents(nil, nil)
	})

	first := ProviderEnvVersion(agent.ID)
	if first == "" {
		t.Fatal("expected a fingerprint")
	}

	ReplaceProviders([]*Provider{{
		ID: 1, Name: "A", Protocol: ProviderProtocolOpenAI,
		BaseURL: "https://a", APIKey: "k1", AuthMode: ProviderAuthAuto,
		Models: []string{"m1", "m2"},
	}})
	if ProviderEnvVersion(agent.ID) == first {
		t.Fatal("adding a curated model must change the fingerprint")
	}

	// The pin is declared even when it is outside the curated list, so it is
	// part of what the process is allowed to resolve.
	before := ProviderEnvVersion(agent.ID)
	UpdateAgent(agent.ID, func(a *Agent) { a.PreferredModel = "m-custom" })
	if ProviderEnvVersion(agent.ID) == before {
		t.Fatal("pinning a custom model must change the fingerprint")
	}
}

// A config-file backend gets the provider's default model and its generated
// catalog written into the file, and codex reads that file once at startup.
// Editing the model list must therefore respawn the connection: without it the
// live process kept serving model/list from the previous catalog, which is the
// "picker shows one model, codex sends another" failure.
func TestProviderEnvVersion_ChangesWithConfigFileModels(t *testing.T) {
	ReplaceProviders([]*Provider{{
		ID: 1, Name: "A", Protocol: ProviderProtocolOpenAI,
		BaseURL: "https://a", APIKey: "k1", AuthMode: ProviderAuthAuto,
		Models: []string{"m1"}, DefaultModel: "m1",
	}})
	pid := int64(1)
	agent := &Agent{ID: "configfile-models-agent", Backend: "codex", ProviderID: &pid}
	ReplaceAgents(map[string]*Agent{agent.ID: agent}, []*Agent{agent})
	t.Cleanup(func() {
		ReplaceProviders(nil)
		ReplaceAgents(nil, nil)
	})

	first := ProviderEnvVersion(agent.ID)
	if first == "" {
		t.Fatal("expected a fingerprint")
	}

	ReplaceProviders([]*Provider{{
		ID: 1, Name: "A", Protocol: ProviderProtocolOpenAI,
		BaseURL: "https://a", APIKey: "k1", AuthMode: ProviderAuthAuto,
		Models: []string{"m1", "m2"}, DefaultModel: "m1",
	}})
	if ProviderEnvVersion(agent.ID) == first {
		t.Fatal("adding a curated model must change the fingerprint for a config-file backend")
	}

	before := ProviderEnvVersion(agent.ID)
	ReplaceProviders([]*Provider{{
		ID: 1, Name: "A", Protocol: ProviderProtocolOpenAI,
		BaseURL: "https://a", APIKey: "k1", AuthMode: ProviderAuthAuto,
		Models: []string{"m1", "m2"}, DefaultModel: "m2",
	}})
	if ProviderEnvVersion(agent.ID) == before {
		t.Fatal("changing the provider's default model must change the fingerprint")
	}
}

func TestValidDeployment(t *testing.T) {
	cases := []struct {
		deployment string
		want       bool
	}{
		{"", true}, // no edition selected
		{ProviderDeploymentInternal, true},
		{ProviderDeploymentIOA, true},
		{ProviderDeploymentCloudhosted, true},
		{ProviderDeploymentSelfhosted, true},
		{"enterprise", false},
		{"Cloudhosted", false}, // callers normalize before validating
	}
	for _, tc := range cases {
		if got := ValidDeployment(tc.deployment); got != tc.want {
			t.Errorf("ValidDeployment(%q) = %v, want %v", tc.deployment, got, tc.want)
		}
	}
}

func TestDeploymentNeedsEndpoint(t *testing.T) {
	cases := []struct {
		deployment string
		want       bool
	}{
		// A customer-defined address is the whole point of these two editions.
		{ProviderDeploymentCloudhosted, true},
		{ProviderDeploymentSelfhosted, true},
		// The internal / iOA editions have a fixed host.
		{ProviderDeploymentInternal, false},
		{ProviderDeploymentIOA, false},
		{"", false},
	}
	for _, tc := range cases {
		if got := DeploymentNeedsEndpoint(tc.deployment); got != tc.want {
			t.Errorf("DeploymentNeedsEndpoint(%q) = %v, want %v", tc.deployment, got, tc.want)
		}
	}
}

// The kind separates a user-configured service from the backend's own token.
// Legacy rows (empty kind) must normalize to custom so they keep working.
func TestProviderKindNormalization(t *testing.T) {
	p := Provider{Name: "Legacy", Protocol: ProviderProtocolAnthropic}.Normalized()
	if p.Kind != ProviderKindCustom {
		t.Fatalf("empty kind normalized to %q, want %q", p.Kind, ProviderKindCustom)
	}
	if !ValidProviderKind(ProviderKindOfficial) || !ValidProviderKind(ProviderKindCustom) || !ValidProviderKind("") {
		t.Fatal("the two declared kinds and the empty legacy value must be valid")
	}
	if ValidProviderKind("bogus") {
		t.Fatal("an unknown kind must be rejected")
	}
}
