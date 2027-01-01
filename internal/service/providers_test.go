package service_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/agentstore"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
	"clawbench/internal/testfixtures"
)

// saveTestHarness writes a harness row so an agent saved with this vendor has a
// harness to point at (the vendor is no longer an agents column).
func saveTestHarness(t *testing.T, id, vendor string) {
	t.Helper()
	require.NoError(t, model.SaveHarness(store.WriteDB(), &model.Harness{ID: id, Vendor: vendor, Name: id}))
}

func setupProvidersDB(t *testing.T) {
	t.Helper()
	db, err := testfixtures.InMemoryDB()
	require.NoError(t, err)
	// Sandbox the data dir too. Provider bindings to a config-directory backend
	// WRITE files under {DataDir}/providers/agents/, so a test that leaves
	// DataDir at its default scribbles into the source tree (it did: a stray
	// internal/service/providers/agents/... appeared after a test run) and can
	// collide with a real installation's data.
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		model.DataDir = origDataDir
		_ = db.Close()
		model.ReplaceProviders(nil)
	})

	// The provider validator asks the backend capability table whether an owner
	// accepts a vendor token (validateProviderFields -> BackendSupportsOfficialToken).
	// That table is normally populated from the backend plugin packages, which this
	// package must not import, so without this the table is empty and every
	// official-token row is rejected with "backend has no official token" — the
	// tests would then be asserting against an empty world rather than the rule.
	//
	// Only the two properties under test are declared: which backends take a
	// vendor token, and which store it as an own-service (private) credential.
	// Not parallel: SetBackendRegistryForTest swaps a package-level value.
	t.Cleanup(model.SetBackendRegistryForTest([]model.BackendSpec{
		{Backend: "claude", Name: "Claude", OfficialToken: true},
		{Backend: "grok", Name: "Grok", OfficialToken: true},
		{Backend: "codebuddy", Name: "CodeBuddy", OfficialToken: true},
		{Backend: "qoder", Name: "Qoder", OfficialToken: false},
	}))
}

func TestProviderCRUDRoundTrip(t *testing.T) {
	setupProvidersDB(t)

	created, err := service.CreateProvider(model.Provider{
		Name:     "MiniMax",
		Protocol: model.ProviderProtocolAnthropic,
		BaseURL:  "https://api.minimax.io/anthropic",
		APIKey:   "sk-1",
	})
	require.NoError(t, err)
	assert.NotZero(t, created.ID)
	assert.Equal(t, model.ProviderAuthAuto, created.AuthMode, "auth mode must default to auto")

	// The in-memory snapshot the spawn paths read must be updated.
	cached := model.GetProvider(created.ID)
	require.NotNil(t, cached, "provider must be visible to the spawn path after create")
	assert.Equal(t, "sk-1", cached.APIKey)

	list, err := service.ListProviders()
	require.NoError(t, err)
	require.Len(t, list, 1)

	// Empty apiKey on update means "keep the stored secret".
	newURL := "https://api.minimaxi.com/anthropic"
	empty := ""
	updated, err := service.UpdateProvider(created.ID, service.ProviderPatch{BaseURL: &newURL, APIKey: &empty})
	require.NoError(t, err)
	assert.Equal(t, newURL, updated.BaseURL)
	assert.Equal(t, "sk-1", updated.APIKey, "an empty apiKey must not clear the secret")

	// Explicit clear is the only way to remove it.
	updated, err = service.UpdateProvider(created.ID, service.ProviderPatch{ClearAPIKey: true})
	require.NoError(t, err)
	assert.Empty(t, updated.APIKey)

	require.NoError(t, service.DeleteProvider(created.ID, false))
	assert.Nil(t, model.GetProvider(created.ID))
	_, err = service.GetProvider(created.ID)
	assert.ErrorIs(t, err, service.ErrProviderNotFound)
}

func TestProviderNameIsUnique(t *testing.T) {
	setupProvidersDB(t)

	_, err := service.CreateProvider(model.Provider{Name: "Dup", Protocol: model.ProviderProtocolOpenAI})
	require.NoError(t, err)
	_, err = service.CreateProvider(model.Provider{Name: "dup", Protocol: model.ProviderProtocolOpenAI})
	assert.ErrorIs(t, err, service.ErrProviderNameTaken, "names are unique case-insensitively")
}

func TestProviderRejectsInvalidFields(t *testing.T) {
	setupProvidersDB(t)

	_, err := service.CreateProvider(model.Provider{Name: "X", Protocol: "bogus"})
	assert.ErrorIs(t, err, service.ErrProviderInvalid)

	_, err = service.CreateProvider(model.Provider{Name: "", Protocol: model.ProviderProtocolOpenAI})
	assert.ErrorIs(t, err, service.ErrProviderInvalid)

	_, err = service.CreateProvider(model.Provider{Name: "Y", Protocol: model.ProviderProtocolOpenAI, AuthMode: "bogus"})
	assert.ErrorIs(t, err, service.ErrProviderInvalid)
}

func TestDeleteProviderRefusedWhileReferenced(t *testing.T) {
	setupProvidersDB(t)

	p, err := service.CreateProvider(model.Provider{Name: "InUse", Protocol: model.ProviderProtocolAnthropic})
	require.NoError(t, err)

	saveTestHarness(t, "claude", "claude")
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), &model.Agent{
		ID: "a1", Name: "Agent One", HarnessID: "claude", ProviderID: &p.ID,
	}))

	count, err := service.CountAgentsByProvider(p.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	err = service.DeleteProvider(p.ID, false)
	assert.ErrorIs(t, err, service.ErrProviderInUse)

	names, err := service.ProviderAgentNames(p.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"Agent One"}, names)

	// Unbinding makes it deletable again.
	require.NoError(t, agentstore.PatchAgentFields("a1", agentstore.AgentPatch{ClearProviderID: true}))
	require.NoError(t, service.DeleteProvider(p.ID, false))
}

// detachAgents is the confirmed delete from the settings page: the provider row
// and every binding pointing at it go away in one step, and the agent falls back
// to its own CLI config instead of keeping a dangling provider id.
func TestDeleteProviderDetachesAgentsWhenAsked(t *testing.T) {
	setupProvidersDB(t)

	p, err := service.CreateProvider(model.Provider{Name: "Detach", Protocol: model.ProviderProtocolAnthropic})
	require.NoError(t, err)
	saveTestHarness(t, "claude", "claude")
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), &model.Agent{
		ID: "a1", Name: "Agent One", HarnessID: "claude", ProviderID: &p.ID,
	}))
	require.NoError(t, agentstore.LoadAgentsIntoMemory())

	require.NoError(t, service.DeleteProvider(p.ID, true))

	_, err = service.GetProvider(p.ID)
	assert.ErrorIs(t, err, service.ErrProviderNotFound)

	agent := model.GetAgent("a1")
	require.NotNil(t, agent, "detaching must keep the agent, only its binding goes away")
	assert.Nil(t, agent.ProviderID)

	count, err := service.CountAgentsByProvider(p.ID)
	require.NoError(t, err)
	assert.Zero(t, count)
}

func TestUpdateProviderProtocolRejectsIncompatibleAgents(t *testing.T) {
	setupProvidersDB(t)

	p, err := service.CreateProvider(model.Provider{Name: "Proto", Protocol: model.ProviderProtocolAnthropic})
	require.NoError(t, err)
	saveTestHarness(t, "claude", "claude")
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), &model.Agent{
		ID: "claude-agent", Name: "Claude Agent", HarnessID: "claude", ProviderID: &p.ID,
	}))

	openai := model.ProviderProtocolOpenAI
	_, err = service.UpdateProvider(p.ID, service.ProviderPatch{Protocol: &openai})
	var conflict *service.ProviderProtocolConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, []string{"Claude Agent"}, conflict.AgentNames)

	// A protocol both sides support goes through.
	agentP, err := service.CreateProvider(model.Provider{Name: "Proto2", Protocol: model.ProviderProtocolAnthropic})
	require.NoError(t, err)
	saveTestHarness(t, "opencode", "opencode")
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), &model.Agent{
		ID: "opencode-agent", Name: "OpenCode Agent", HarnessID: "opencode", ProviderID: &agentP.ID,
	}))
	_, err = service.UpdateProvider(agentP.ID, service.ProviderPatch{Protocol: &openai})
	assert.NoError(t, err)
}

func TestAgentProviderIDSurvivesReload(t *testing.T) {
	setupProvidersDB(t)

	p, err := service.CreateProvider(model.Provider{Name: "Reload", Protocol: model.ProviderProtocolAnthropic})
	require.NoError(t, err)
	saveTestHarness(t, "claude", "claude")
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), &model.Agent{
		ID: "reload-agent", Name: "Reload Agent", HarnessID: "claude", ProviderID: &p.ID,
	}))

	require.NoError(t, agentstore.LoadAgentsIntoMemory())
	loaded := model.GetAgent("reload-agent")
	require.NotNil(t, loaded)
	require.NotNil(t, loaded.ProviderID, "provider_id must survive the live reload path")
	assert.Equal(t, p.ID, *loaded.ProviderID)

	// Clearing writes NULL, not 0 (0 would be a dangling reference).
	require.NoError(t, agentstore.PatchAgentFields("reload-agent", agentstore.AgentPatch{ClearProviderID: true}))
	require.NoError(t, agentstore.LoadAgentsIntoMemory())
	loaded = model.GetAgent("reload-agent")
	require.NotNil(t, loaded)
	assert.Nil(t, loaded.ProviderID)
}

func TestProviderBindingConflictOnlyForSameBackend(t *testing.T) {
	setupProvidersDB(t)

	p1, err := service.CreateProvider(model.Provider{Name: "P1", Protocol: model.ProviderProtocolOpenAI})
	require.NoError(t, err)
	p2, err := service.CreateProvider(model.Provider{Name: "P2", Protocol: model.ProviderProtocolOpenAI})
	require.NoError(t, err)

	saveTestHarness(t, "codex", "codex")
	saveTestHarness(t, "opencode", "opencode")
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), &model.Agent{ID: "c1", Name: "Codex One", HarnessID: "codex", ProviderID: &p1.ID}))
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), &model.Agent{ID: "o1", Name: "OpenCode One", HarnessID: "opencode", ProviderID: &p1.ID}))

	names, err := service.ProviderBindingConflict("codex", "c2", p2.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"Codex One"}, names, "only same-backend agents conflict")

	names, err = service.ProviderBindingConflict("codex", "c1", p1.ID)
	require.NoError(t, err)
	assert.Empty(t, names, "the agent itself and identical bindings are not conflicts")

	assert.NotEmpty(t, service.ProviderConfigPaths("codex"))
	assert.Empty(t, service.ProviderConfigPaths("claude"), "env backends need no file consent")

	// errors.Is must still work for the sentinel checks used by the handler.
	assert.False(t, errors.Is(service.ErrProviderInUse, service.ErrProviderNotFound))
}

func TestDeleteProviderRefusedWhenSummaryUsesIt(t *testing.T) {
	setupProvidersDB(t)

	p, err := service.CreateProvider(model.Provider{Name: "Summary", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://x", APIKey: "k"})
	require.NoError(t, err)

	pid := p.ID
	model.ConfigInstance.HelperModel.ProviderID = &pid
	t.Cleanup(func() { model.ConfigInstance.HelperModel.ProviderID = nil })

	err = service.DeleteProvider(p.ID, false)
	assert.ErrorIs(t, err, service.ErrProviderUsedBySummary)

	// Switching the summary provider away makes it deletable again.
	model.ConfigInstance.HelperModel.ProviderID = nil
	require.NoError(t, service.DeleteProvider(p.ID, false))
}

func TestUpdateProviderRejectsEmptyBaseURLWhenSummaryUsesIt(t *testing.T) {
	setupProvidersDB(t)

	p, err := service.CreateProvider(model.Provider{Name: "Summary", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://x", APIKey: "k"})
	require.NoError(t, err)
	pid := p.ID
	model.ConfigInstance.HelperModel.ProviderID = &pid
	t.Cleanup(func() { model.ConfigInstance.HelperModel.ProviderID = nil })

	// The summary PATCH refuses to bind a provider without an endpoint; this is
	// the other half — clearing it later must not strand the existing binding.
	empty := ""
	_, err = service.UpdateProvider(p.ID, service.ProviderPatch{BaseURL: &empty})
	assert.ErrorIs(t, err, service.ErrProviderUsedBySummary)

	// Unrelated edits still go through.
	name := "Summary 2"
	_, err = service.UpdateProvider(p.ID, service.ProviderPatch{Name: &name})
	require.NoError(t, err)

	// Once the summary model no longer uses it, the endpoint can be cleared.
	model.ConfigInstance.HelperModel.ProviderID = nil
	_, err = service.UpdateProvider(p.ID, service.ProviderPatch{BaseURL: &empty})
	require.NoError(t, err)
}

func TestUpdateProviderRejectsGeminiWhenSummaryUsesIt(t *testing.T) {
	setupProvidersDB(t)

	p, err := service.CreateProvider(model.Provider{Name: "Summary", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://x", APIKey: "k"})
	require.NoError(t, err)
	pid := p.ID
	model.ConfigInstance.HelperModel.ProviderID = &pid
	t.Cleanup(func() { model.ConfigInstance.HelperModel.ProviderID = nil })

	gemini := model.ProviderProtocolGemini
	_, err = service.UpdateProvider(p.ID, service.ProviderPatch{Protocol: &gemini})
	assert.ErrorIs(t, err, service.ErrProviderUsedBySummary)
}

func TestProviderWireAPIPersistsAndDefaults(t *testing.T) {
	setupProvidersDB(t)

	// Unset means the Responses API, which is what codex always got before the
	// field existed — an old row must not change behavior.
	def, err := service.CreateProvider(model.Provider{Name: "Default", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://x", APIKey: "k"})
	require.NoError(t, err)
	assert.Equal(t, model.ProviderWireResponses, def.WireAPI)

	chat, err := service.CreateProvider(model.Provider{
		Name: "ChatOnly", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://y", APIKey: "k",
		WireAPI: model.ProviderWireChat,
	})
	require.NoError(t, err)
	assert.Equal(t, model.ProviderWireChat, chat.WireAPI)

	read, err := service.GetProvider(chat.ID)
	require.NoError(t, err)
	assert.Equal(t, model.ProviderWireChat, read.WireAPI, "the column must survive a round trip")

	// The in-memory snapshot is what the codex block is rendered from.
	assert.Equal(t, model.ProviderWireChat, model.GetProvider(chat.ID).WireAPI)

	responses := model.ProviderWireResponses
	updated, err := service.UpdateProvider(chat.ID, service.ProviderPatch{WireAPI: &responses})
	require.NoError(t, err)
	assert.Equal(t, model.ProviderWireResponses, updated.WireAPI)

	// Fail fast on a value codex would not understand.
	bogus := "grpc"
	_, err = service.UpdateProvider(chat.ID, service.ProviderPatch{WireAPI: &bogus})
	assert.ErrorIs(t, err, service.ErrProviderInvalid)
}

func TestProviderModelsPersistAndNormalize(t *testing.T) {
	setupProvidersDB(t)

	created, err := service.CreateProvider(model.Provider{
		Name: "GW", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://gw.example/v1", APIKey: "k",
		Models: []string{" m1 ", "m2", "m1", ""},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"m1", "m2"}, created.Models)
	// An unset default falls back to the first curated model.
	assert.Equal(t, "m1", created.DefaultModel)

	read, err := service.GetProvider(created.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"m1", "m2"}, read.Models)
	assert.Equal(t, "m1", read.DefaultModel)

	models := []string{"m3"}
	def := "m3"
	updated, err := service.UpdateProvider(created.ID, service.ProviderPatch{Models: &models, DefaultModel: &def})
	require.NoError(t, err)
	assert.Equal(t, []string{"m3"}, updated.Models)
	assert.Equal(t, "m3", updated.DefaultModel)

	// A default outside the list is corrected rather than stored.
	def = "nope"
	updated, err = service.UpdateProvider(created.ID, service.ProviderPatch{DefaultModel: &def})
	require.NoError(t, err)
	assert.Equal(t, "m3", updated.DefaultModel)
}

// Emptying a provider's model list breaks every agent bound to it through a
// config-directory backend: the file no longer declares any model, so the CLI
// cannot resolve an id. The bind-time check cannot catch this because the
// binding already exists — the edit itself has to be refused.
func TestProviderUpdate_RefusesEmptyingModelsWhileConfigDirAgentBound(t *testing.T) {
	setupProvidersDB(t)

	created, err := service.CreateProvider(model.Provider{
		Name: "WithModels", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: "https://api.deepseek.com/v1", APIKey: "k", Models: []string{"m1"},
	})
	require.NoError(t, err)

	agent := &model.Agent{ID: "pi-agent", Name: "Pi Agent", Backend: "pi", ProviderID: &created.ID}
	model.ReplaceAgents(map[string]*model.Agent{agent.ID: agent}, []*model.Agent{agent})

	// An env-driven agent does not care about the list, so it must not block.
	// zcode is env-driven: nothing on disk declares its models, so it must not
	// block. (claude used to stand in here, but it now writes a config directory
	// too.)
	envProvider, err := service.CreateProvider(model.Provider{
		Name: "ZcodeP", Protocol: model.ProviderProtocolAnthropic,
		BaseURL: "https://x/anthropic", APIKey: "k", Models: []string{"m1"},
	})
	require.NoError(t, err)
	envAgent := &model.Agent{ID: "zcode-agent", Name: "Zcode Agent", Backend: "zcode", ProviderID: &envProvider.ID}
	model.ReplaceAgents(
		map[string]*model.Agent{agent.ID: agent, envAgent.ID: envAgent},
		[]*model.Agent{agent, envAgent},
	)

	empty := []string{}
	_, err = service.UpdateProvider(created.ID, service.ProviderPatch{Models: &empty})
	require.Error(t, err)
	var conflict *service.ProviderModelsConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Contains(t, conflict.AgentNames, "Pi Agent")
	assert.NotContains(t, conflict.AgentNames, "Zcode Agent",
		"only config-directory agents depend on the declared list")

	// The row is untouched by the refused update.
	stored, err := service.GetProvider(created.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"m1"}, stored.Models)

	// The env-driven provider CAN be emptied: nothing on disk declares its models.
	_, err = service.UpdateProvider(envProvider.ID, service.ProviderPatch{Models: &empty})
	require.NoError(t, err)
}

// An auth mode no backend can express is a dead row: it saved fine, the test
// button went green, and every turn then failed with "does not support Bearer
// auth". Rejecting it at write time is the only place the user can still see
// which field is wrong.
//
// Only gemini+bearer remains dead. openai+bearer used to be listed here too, but
// that was true only while no OpenAI-protocol backend declared an AuthToken:
// CodeBuddy reads CODEBUDDY_AUTH_TOKEN as a bearer token on its /chat/completions
// path, so the combination is real now.
func TestProviderRejectsDeadAuthMode(t *testing.T) {
	setupProvidersDB(t)

	for _, tc := range []struct {
		name     string
		protocol string
		auth     string
	}{
		{name: "gemini+bearer", protocol: model.ProviderProtocolGemini, auth: model.ProviderAuthBearer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := service.CreateProvider(model.Provider{
				Name: tc.name, Protocol: tc.protocol, BaseURL: "https://gw.example", APIKey: "k", AuthMode: tc.auth,
			})
			require.ErrorIs(t, err, service.ErrProviderInvalid)
			assert.Contains(t, err.Error(), tc.auth, "the error must name the auth mode")
			assert.Contains(t, err.Error(), tc.protocol, "the error must name the protocol")
		})
	}

	// The two combinations that must keep working: anthropic gateways that only
	// accept a Bearer token, and the x-api-key default everywhere else.
	anthropicBearer, err := service.CreateProvider(model.Provider{
		Name: "AnthropicBearer", Protocol: model.ProviderProtocolAnthropic, BaseURL: "https://gw.example", APIKey: "k",
		AuthMode: model.ProviderAuthBearer,
	})
	require.NoError(t, err, "anthropic + bearer is a real gateway mode")
	assert.Equal(t, model.ProviderAuthBearer, anthropicBearer.AuthMode)

	openaiKey, err := service.CreateProvider(model.Provider{
		Name: "OpenAIKey", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://gw.example", APIKey: "k",
		AuthMode: model.ProviderAuthAPIKey,
	})
	require.NoError(t, err)
	assert.Equal(t, model.ProviderAuthAPIKey, openaiKey.AuthMode)

	// openai + bearer is accepted now (CodeBuddy reads a bearer token), so the
	// "editing into a dead combination" case uses gemini instead.
	openaiBearer := model.ProviderAuthBearer
	updated, err := service.UpdateProvider(openaiKey.ID, service.ProviderPatch{AuthMode: &openaiBearer})
	require.NoError(t, err, "openai + bearer is reachable through CodeBuddy")
	assert.Equal(t, model.ProviderAuthBearer, updated.AuthMode)

	gemini, err := service.CreateProvider(model.Provider{
		Name: "GeminiKey", Protocol: model.ProviderProtocolGemini, BaseURL: "https://gw.example", APIKey: "k",
		AuthMode: model.ProviderAuthAPIKey,
	})
	require.NoError(t, err)
	_, err = service.UpdateProvider(gemini.ID, service.ProviderPatch{AuthMode: &openaiBearer})
	assert.ErrorIs(t, err, service.ErrProviderInvalid)

	// ...and the row is untouched by the rejected update.
	stored, err := service.GetProvider(gemini.ID)
	require.NoError(t, err)
	assert.Equal(t, model.ProviderAuthAPIKey, stored.AuthMode)
}

// The settings form branches on detail.field to replace the raw reason with its
// own wording, so the service has to name the field it rejected — a bare
// "invalid provider" can only be shown verbatim.
func TestProviderValidationErrorNamesField(t *testing.T) {
	setupProvidersDB(t)

	cases := []struct {
		name  string
		p     model.Provider
		field string
	}{
		{
			name:  "dead auth mode",
			p:     model.Provider{Name: "A", Protocol: model.ProviderProtocolGemini, AuthMode: model.ProviderAuthBearer},
			field: "authMode",
		},
		{
			name:  "unknown auth mode",
			p:     model.Provider{Name: "B", Protocol: model.ProviderProtocolOpenAI, AuthMode: "bogus"},
			field: "authMode",
		},
		{
			name:  "unknown protocol",
			p:     model.Provider{Name: "C", Protocol: "bogus"},
			field: "protocol",
		},
		{
			name:  "missing name",
			p:     model.Provider{Protocol: model.ProviderProtocolOpenAI},
			field: "name",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := service.CreateProvider(tc.p)
			require.ErrorIs(t, err, service.ErrProviderInvalid, "the sentinel must keep working")
			var fieldErr *service.ProviderFieldError
			require.ErrorAs(t, err, &fieldErr)
			assert.Equal(t, tc.field, fieldErr.Field)
			assert.NotEmpty(t, fieldErr.Reason)
			// The message keeps the historical shape so logs stay readable.
			assert.Contains(t, err.Error(), "invalid provider:")
		})
	}
}

// ── Aggregate queries the settings list uses ──────────────────

// The list page renders a usage badge per row from ONE query, and the names of
// the agents behind it from another; both must be keyed by provider id and
// ignore unbound agents.
func TestProviderUsageCountsAndAgentNamesAll(t *testing.T) {
	setupProvidersDB(t)

	p1, err := service.CreateProvider(model.Provider{Name: "P1", Protocol: model.ProviderProtocolAnthropic})
	require.NoError(t, err)
	p2, err := service.CreateProvider(model.Provider{Name: "P2", Protocol: model.ProviderProtocolAnthropic})
	require.NoError(t, err)
	unused, err := service.CreateProvider(model.Provider{Name: "Unused", Protocol: model.ProviderProtocolAnthropic})
	require.NoError(t, err)

	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), &model.Agent{ID: "a1", Name: "Zeta", Backend: "claude", ProviderID: &p1.ID}))
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), &model.Agent{ID: "a2", Name: "Alpha", Backend: "claude", ProviderID: &p1.ID}))
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), &model.Agent{ID: "a3", Name: "Solo", Backend: "claude", ProviderID: &p2.ID}))
	// Unbound agents must not appear anywhere in the aggregates.
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), &model.Agent{ID: "a4", Name: "Free", Backend: "claude"}))

	counts, err := service.ProviderUsageCounts()
	require.NoError(t, err)
	assert.Equal(t, map[int64]int{p1.ID: 2, p2.ID: 1}, counts)
	assert.NotContains(t, counts, unused.ID, "a provider with no agents has no entry")

	names, err := service.ProviderAgentNamesAll()
	require.NoError(t, err)
	assert.Equal(t, []string{"Alpha", "Zeta"}, names[p1.ID], "names must be ordered")
	assert.Equal(t, []string{"Solo"}, names[p2.ID])
	assert.NotContains(t, names, unused.ID)
	for _, list := range names {
		assert.NotContains(t, list, "Free")
	}

	// The single-provider variants must agree with the aggregate.
	one, err := service.ProviderAgentNames(p1.ID)
	require.NoError(t, err)
	assert.Equal(t, names[p1.ID], one)
}

// ── Update/delete edge cases ─────────────────────────────────

func TestUpdateProvider_UnknownID(t *testing.T) {
	setupProvidersDB(t)
	name := "x"
	_, err := service.UpdateProvider(4242, service.ProviderPatch{Name: &name})
	assert.ErrorIs(t, err, service.ErrProviderNotFound)
}

// Renaming onto a name another row already holds is the same conflict as
// creating a duplicate — including the case-insensitive match.
func TestUpdateProvider_RenameOntoExistingName(t *testing.T) {
	setupProvidersDB(t)

	first, err := service.CreateProvider(model.Provider{Name: "Taken", Protocol: model.ProviderProtocolOpenAI})
	require.NoError(t, err)
	second, err := service.CreateProvider(model.Provider{Name: "Other", Protocol: model.ProviderProtocolOpenAI})
	require.NoError(t, err)

	dup := "taken"
	_, err = service.UpdateProvider(second.ID, service.ProviderPatch{Name: &dup})
	assert.ErrorIs(t, err, service.ErrProviderNameTaken)

	// The rejected update must not have partially applied.
	stored, err := service.GetProvider(second.ID)
	require.NoError(t, err)
	assert.Equal(t, "Other", stored.Name)
	assert.NotEqual(t, first.ID, second.ID)

	// Renaming a row to its own name is not a conflict (the id is excluded).
	own := "Taken"
	_, err = service.UpdateProvider(first.ID, service.ProviderPatch{Name: &own})
	require.NoError(t, err)
}

func TestDeleteProvider_UnknownID(t *testing.T) {
	setupProvidersDB(t)
	assert.ErrorIs(t, service.DeleteProvider(999, false), service.ErrProviderNotFound)
}

// presetId links a row back to the catalog and is editable independently of the
// other fields; a non-empty apiKey replaces the stored secret.
func TestProviderPatch_PresetIDAndAPIKey(t *testing.T) {
	setupProvidersDB(t)

	created, err := service.CreateProvider(model.Provider{
		Name: "GW", Protocol: model.ProviderProtocolOpenAI, APIKey: "sk-old",
	})
	require.NoError(t, err)
	assert.Empty(t, created.PresetID)

	preset := "deepseek"
	key := "sk-new"
	updated, err := service.UpdateProvider(created.ID, service.ProviderPatch{PresetID: &preset, APIKey: &key})
	require.NoError(t, err)
	assert.Equal(t, "deepseek", updated.PresetID)
	assert.Equal(t, "sk-new", updated.APIKey)

	stored, err := service.GetProvider(created.ID)
	require.NoError(t, err)
	assert.Equal(t, "deepseek", stored.PresetID)
	assert.Equal(t, "sk-new", stored.APIKey)
}

func TestProviderProtocolConflictError_Message(t *testing.T) {
	err := &service.ProviderProtocolConflictError{AgentNames: []string{"A", "B"}}
	assert.Equal(t, "provider protocol is not supported by agents: A, B", err.Error())
}

// ── Rows that predate the JSON column ────────────────────────

// Older rows may carry an empty or corrupt `models` column; the read path must
// degrade to "not curated" instead of failing the whole list.
func TestProviderModelsColumn_DegradesOnEmptyOrCorruptJSON(t *testing.T) {
	setupProvidersDB(t)

	insert := func(name, modelsJSON string) int64 {
		res, err := store.WriteExec(`INSERT INTO providers
			(name, protocol, base_url, api_key, auth_mode, preset_id, models, default_model, wire_api)
			VALUES (?, 'openai', '', '', 'auto', '', ?, '', 'responses')`, name, modelsJSON)
		require.NoError(t, err)
		id, err := res.LastInsertId()
		require.NoError(t, err)
		return id
	}

	emptyID := insert("EmptyModels", "")
	corruptID := insert("CorruptModels", "{not json")

	require.NoError(t, service.LoadProvidersIntoMemory())

	for _, tc := range []struct {
		name string
		id   int64
	}{
		{"empty column", emptyID},
		{"corrupt json", corruptID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := service.GetProvider(tc.id)
			require.NoError(t, err)
			assert.Nil(t, p.Models, "an unreadable model list must read as 'not curated'")

			// The spawn path reads the same snapshot, so it must agree.
			cached := model.GetProvider(tc.id)
			require.NotNil(t, cached)
			assert.Nil(t, cached.Models)
		})
	}
}

// ── Database failures ────────────────────────────────────────

// The provider tables are read on every spawn, so a broken schema must surface
// as an error rather than an empty list that silently disables providers.
func TestProviderReads_ReportSchemaFailures(t *testing.T) {
	setupProvidersDB(t)

	_, err := service.CreateProvider(model.Provider{Name: "P", Protocol: model.ProviderProtocolOpenAI})
	require.NoError(t, err)
	require.NoError(t, service.LoadProvidersIntoMemory())

	_, err = store.WriteExec("DROP TABLE providers")
	require.NoError(t, err)

	assert.Error(t, service.LoadProvidersIntoMemory())
	_, err = service.ListProviders()
	assert.Error(t, err)
	_, err = service.GetProvider(1)
	require.Error(t, err)
	assert.NotErrorIs(t, err, service.ErrProviderNotFound,
		"a schema failure must not be reported as a missing row")

	// The duplicate-name lookup fails closed: refusing a create is the only
	// safe answer when uniqueness cannot be checked.
	_, err = service.CreateProvider(model.Provider{Name: "Q", Protocol: model.ProviderProtocolOpenAI})
	assert.ErrorIs(t, err, service.ErrProviderNameTaken)
}

func TestProviderAgentQueries_ReportSchemaFailures(t *testing.T) {
	setupProvidersDB(t)

	p, err := service.CreateProvider(model.Provider{Name: "P", Protocol: model.ProviderProtocolAnthropic})
	require.NoError(t, err)

	_, err = store.WriteExec("DROP TABLE agents")
	require.NoError(t, err)

	_, err = service.CountAgentsByProvider(p.ID)
	assert.Error(t, err)

	_, err = service.ProviderUsageCounts()
	assert.Error(t, err)

	_, err = service.ProviderAgentNames(p.ID)
	assert.Error(t, err)

	_, err = service.ProviderAgentNamesAll()
	assert.Error(t, err)

	// Deleting cannot prove the provider is unused, so it must refuse.
	assert.Error(t, service.DeleteProvider(p.ID, false))
}

// A protocol change consults the bound agents; if that query fails the change
// must be refused rather than silently dropping the compatibility guard.
func TestUpdateProviderProtocolChange_FailsWhenAgentsUnreadable(t *testing.T) {
	setupProvidersDB(t)

	p, err := service.CreateProvider(model.Provider{Name: "P", Protocol: model.ProviderProtocolAnthropic})
	require.NoError(t, err)
	_, err = store.WriteExec("DROP TABLE agents")
	require.NoError(t, err)

	openai := model.ProviderProtocolOpenAI
	_, err = service.UpdateProvider(p.ID, service.ProviderPatch{Protocol: &openai})
	require.Error(t, err)
	assert.NotErrorIs(t, err, service.ErrProviderInvalid)

	// The row is untouched.
	stored, err := service.GetProvider(p.ID)
	require.NoError(t, err)
	assert.Equal(t, model.ProviderProtocolAnthropic, stored.Protocol)
}

// The write statements themselves can fail (constraint, disk, schema): each
// path must report a wrapped error instead of pretending the row was written.
func TestProviderWrites_ReportStatementFailures(t *testing.T) {
	setupProvidersDB(t)

	_, err := service.CreateProvider(model.Provider{Name: "Keep", Protocol: model.ProviderProtocolOpenAI})
	require.NoError(t, err)

	_, err = store.WriteExec(`CREATE TRIGGER reject_provider_insert BEFORE INSERT ON providers
		BEGIN SELECT RAISE(ABORT, 'insert blocked'); END`)
	require.NoError(t, err)
	_, err = service.CreateProvider(model.Provider{Name: "New", Protocol: model.ProviderProtocolOpenAI})
	require.Error(t, err)
	assert.NotErrorIs(t, err, service.ErrProviderNameTaken, "a blocked insert is not a name conflict")
	assert.Contains(t, err.Error(), "insert provider")

	_, err = store.WriteExec("DROP TRIGGER reject_provider_insert")
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TRIGGER reject_provider_update BEFORE UPDATE ON providers
		BEGIN SELECT RAISE(ABORT, 'update blocked'); END`)
	require.NoError(t, err)
	name := "Renamed"
	_, err = service.UpdateProvider(1, service.ProviderPatch{Name: &name})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "update provider")

	_, err = store.WriteExec("DROP TRIGGER reject_provider_update")
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TRIGGER reject_provider_delete BEFORE DELETE ON providers
		BEGIN SELECT RAISE(ABORT, 'delete blocked'); END`)
	require.NoError(t, err)
	err = service.DeleteProvider(1, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "delete provider")

	// The row survived every rejected write.
	stored, err := service.GetProvider(1)
	require.NoError(t, err)
	assert.Equal(t, "Keep", stored.Name)
}

// provider_id is TEXT in a corrupt/hand-edited database; the aggregate query
// must report the scan failure instead of silently dropping the count.
func TestProviderUsageCounts_ReportsScanFailure(t *testing.T) {
	setupProvidersDB(t)

	_, err := store.WriteExec("DROP TABLE agents")
	require.NoError(t, err)
	_, err = store.WriteExec("CREATE TABLE agents (id TEXT, name TEXT, harness_id TEXT, provider_id TEXT)")
	require.NoError(t, err)
	_, err = store.WriteExec("INSERT INTO agents (id, name, harness_id, provider_id) VALUES ('a', 'A', 'claude', 'not-a-number')")
	require.NoError(t, err)

	_, err = service.ProviderUsageCounts()
	assert.Error(t, err)
}

// Two clients can race between the name check and the write. The loser hits the
// UNIQUE index, and must still get the friendly "name taken" answer instead of
// a raw driver error the settings dialog cannot explain.
func TestProviderWrites_TranslateUniqueConstraintRace(t *testing.T) {
	setupProvidersDB(t)

	_, err := service.CreateProvider(model.Provider{Name: "Keep", Protocol: model.ProviderProtocolOpenAI})
	require.NoError(t, err)

	_, err = store.WriteExec(`CREATE TRIGGER race_provider_insert BEFORE INSERT ON providers
		BEGIN SELECT RAISE(ABORT, 'UNIQUE constraint failed: providers.name'); END`)
	require.NoError(t, err)
	_, err = service.CreateProvider(model.Provider{Name: "Racer", Protocol: model.ProviderProtocolOpenAI})
	assert.ErrorIs(t, err, service.ErrProviderNameTaken, "a lost insert race is a name conflict, not a 500")

	_, err = store.WriteExec("DROP TRIGGER race_provider_insert")
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TRIGGER race_provider_update BEFORE UPDATE ON providers
		BEGIN SELECT RAISE(ABORT, 'UNIQUE constraint failed: providers.name'); END`)
	require.NoError(t, err)
	name := "Racer"
	_, err = service.UpdateProvider(1, service.ProviderPatch{Name: &name})
	assert.ErrorIs(t, err, service.ErrProviderNameTaken, "a lost update race is a name conflict, not a 500")
}

// The own-service editions are a property of the private protocol: an edition
// only means something there, and the two enterprise editions live at an
// address the customer defines, so the two fields constrain each other.
func TestProviderDeploymentRules(t *testing.T) {
	setupProvidersDB(t)

	// Enterprise edition with its address: the one combination that must save.
	enterprise, err := service.CreateProvider(model.Provider{
		Name: "Enterprise", Protocol: model.ProviderProtocolPrivate, APIKey: "k",
		Backend: "codebuddy", Deployment: model.ProviderDeploymentSelfhosted, BaseURL: "https://cb.example.com",
	})
	require.NoError(t, err)
	assert.Equal(t, model.ProviderDeploymentSelfhosted, enterprise.Deployment)
	assert.Equal(t, "https://cb.example.com", enterprise.BaseURL)

	// The hosted account keeps working with no edition and no address, which is
	// what every row written before the column existed looks like.
	hosted, err := service.CreateProvider(model.Provider{
		Name: "Hosted", Protocol: model.ProviderProtocolPrivate, APIKey: "k", Backend: "codebuddy",
	})
	require.NoError(t, err)
	assert.Empty(t, hosted.Deployment)
	assert.Empty(t, hosted.BaseURL)

	cases := []struct {
		name  string
		p     model.Provider
		field string
	}{
		{
			name:  "enterprise edition without an address",
			p:     model.Provider{Name: "NoAddr", Protocol: model.ProviderProtocolPrivate, Backend: "codebuddy", Deployment: model.ProviderDeploymentCloudhosted},
			field: "baseUrl",
		},
		{
			name:  "address without an enterprise edition",
			p:     model.Provider{Name: "StrayAddr", Protocol: model.ProviderProtocolPrivate, Backend: "codebuddy", BaseURL: "https://x.example"},
			field: "baseUrl",
		},
		{
			name:  "edition on a third-party protocol",
			p:     model.Provider{Name: "WrongProto", Protocol: model.ProviderProtocolOpenAI, Deployment: model.ProviderDeploymentInternal},
			field: "deployment",
		},
		{
			name:  "credential without an owner backend",
			p:     model.Provider{Name: "NoOwner", Protocol: model.ProviderProtocolPrivate},
			field: "backend",
		},
		{
			name:  "owner without an own service",
			p:     model.Provider{Name: "WrongOwner", Protocol: model.ProviderProtocolPrivate, Backend: "claude"},
			field: "backend",
		},
		{
			name:  "edition on a backend that has none",
			p:     model.Provider{Name: "CursorEdition", Protocol: model.ProviderProtocolPrivate, Backend: "cursor", Deployment: model.ProviderDeploymentIOA},
			field: "deployment",
		},
		{
			name:  "backend on a third-party protocol",
			p:     model.Provider{Name: "MixedOwner", Protocol: model.ProviderProtocolOpenAI, Backend: "codebuddy"},
			field: "backend",
		},
		{
			name:  "unknown edition",
			p:     model.Provider{Name: "Bogus", Protocol: model.ProviderProtocolPrivate, Backend: "codebuddy", Deployment: "bogus"},
			field: "deployment",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := service.CreateProvider(tc.p)
			require.ErrorIs(t, err, service.ErrProviderInvalid)
			var fieldErr *service.ProviderFieldError
			require.ErrorAs(t, err, &fieldErr)
			assert.Equal(t, tc.field, fieldErr.Field)
		})
	}
}

// An official-token row is stored in the same table as a custom provider; the
// kind is what tells them apart, so it must survive the round trip.
func TestProviderKindRoundTrip(t *testing.T) {
	setupProvidersDB(t)

	created, err := service.CreateProvider(model.Provider{
		Name:     "Claude 官方 Token",
		Protocol: model.ProviderProtocolAnthropic,
		APIKey:   "sk-ant",
		Kind:     model.ProviderKindOfficial,
		Backend:  "claude",
	})
	require.NoError(t, err)
	assert.Equal(t, model.ProviderKindOfficial, created.Kind)

	got, err := service.GetProvider(created.ID)
	require.NoError(t, err)
	assert.Equal(t, model.ProviderKindOfficial, got.Kind)
	assert.Equal(t, "sk-ant", got.APIKey)
}

// A vendor token names the backend that issued it even when it keeps the
// vendor's native protocol; any other provider naming a backend is a mistake
// (the backend would be ignored, and the row would bind anywhere).
func TestProviderBackendOwnershipValidation(t *testing.T) {
	setupProvidersDB(t)

	official, err := service.CreateProvider(model.Provider{
		Name:     "Claude 官方 Token",
		Protocol: model.ProviderProtocolAnthropic,
		APIKey:   "sk-ant",
		Kind:     model.ProviderKindOfficial,
		Backend:  "claude",
	})
	require.NoError(t, err)
	assert.Equal(t, "claude", official.Backend)

	// The owner must actually accept tokens.
	_, err = service.CreateProvider(model.Provider{
		Name:     "Not a token backend",
		Protocol: model.ProviderProtocolAnthropic,
		APIKey:   "sk-x",
		Kind:     model.ProviderKindOfficial,
		Backend:  "qoder",
	})
	assert.ErrorIs(t, err, service.ErrProviderInvalid)

	// A vendor token without an owner would be an ordinary key any backend
	// could bind; it is refused rather than saved as a half-token.
	_, err = service.CreateProvider(model.Provider{
		Name:     "Orphan token",
		Protocol: model.ProviderProtocolAnthropic,
		APIKey:   "sk-x",
		Kind:     model.ProviderKindOfficial,
	})
	assert.ErrorIs(t, err, service.ErrProviderInvalid)

	// A custom endpoint belongs to no backend.
	_, err = service.CreateProvider(model.Provider{
		Name:     "Custom names a backend",
		Protocol: model.ProviderProtocolAnthropic,
		APIKey:   "sk-x",
		Backend:  "claude",
	})
	assert.ErrorIs(t, err, service.ErrProviderInvalid)
}

// TestSetProviderModelWindows_PersistsAndSkipsNoOpUpdates pins the write path
// for reported context windows: storing them, keeping them out of the clear on
// an unrelated edit, clearing them when the endpoint moves, and doing nothing
// when the value is already identical (the picker probes on every open).
func TestSetProviderModelWindows_PersistsAndSkipsNoOpUpdates(t *testing.T) {
	setupProvidersDB(t)

	p, err := service.CreateProvider(model.Provider{
		Name: "W", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://a.example/v1", APIKey: "k",
		Models: []string{"m"},
	})
	require.NoError(t, err)

	require.NoError(t, service.SetProviderModelWindows(p.ID, map[string]int{"m": 250000}))
	got, err := service.GetProvider(p.ID)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"m": 250000}, got.ModelWindows)
	require.Equal(t, 250000, model.GetProvider(p.ID).ReportedContextWindow("m"),
		"the in-memory snapshot the turn reads must carry the window")

	// A no-op write must not touch the row at all.
	before := got.UpdatedAt
	require.NoError(t, service.SetProviderModelWindows(p.ID, map[string]int{"m": 250000}))
	after, err := service.GetProvider(p.ID)
	require.NoError(t, err)
	require.Equal(t, before, after.UpdatedAt)

	// An unrelated edit (just the key) keeps the reported windows.
	key := "k2"
	_, err = service.UpdateProvider(p.ID, service.ProviderPatch{APIKey: &key})
	require.NoError(t, err)
	got, _ = service.GetProvider(p.ID)
	require.Equal(t, map[string]int{"m": 250000}, got.ModelWindows)

	// Moving the endpoint invalidates the reported windows: they described the
	// old endpoint and would outrank the catalog with a stale number.
	newURL := "https://b.example/v1"
	_, err = service.UpdateProvider(p.ID, service.ProviderPatch{BaseURL: &newURL})
	require.NoError(t, err)
	got, _ = service.GetProvider(p.ID)
	require.Nil(t, got.ModelWindows, "a new endpoint must drop the old endpoint's windows")

	// An empty map clears them.
	require.NoError(t, service.SetProviderModelWindows(p.ID, map[string]int{"m": 250000}))
	require.NoError(t, service.SetProviderModelWindows(p.ID, nil))
	got, _ = service.GetProvider(p.ID)
	require.Nil(t, got.ModelWindows)

	require.Error(t, service.SetProviderModelWindows(0, map[string]int{"m": 1}))
	require.ErrorIs(t, service.SetProviderModelWindows(99999, map[string]int{"m": 1}), service.ErrProviderNotFound)
}

// TestSetProviderModelWindows_NormalizesBeforeStoring pins that values that
// cannot be a window never reach the database, even via this exported entry
// point.
func TestSetProviderModelWindows_NormalizesBeforeStoring(t *testing.T) {
	setupProvidersDB(t)
	p, err := service.CreateProvider(model.Provider{
		Name: "N", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://n.example/v1", APIKey: "k",
	})
	require.NoError(t, err)

	require.NoError(t, service.SetProviderModelWindows(p.ID, map[string]int{
		"ok": 100000, "zero": 0, "negative": -5, "huge": model.MaxReportedContextWindow + 1, "models/g": 1048576,
	}))
	got, _ := service.GetProvider(p.ID)
	require.Equal(t, map[string]int{"ok": 100000, "g": 1048576}, got.ModelWindows)
}

// TestProviderContextWindowsPersistAndWin pins the user-configured per-model
// window: it is validated on save, survives an unrelated update, and takes
// precedence in the lookup over the endpoint report and the catalog.
func TestProviderContextWindowsPersistAndWin(t *testing.T) {
	setupProvidersDB(t)

	p, err := service.CreateProvider(model.Provider{
		Name: "W", Protocol: model.ProviderProtocolOpenAI, BaseURL: "http://127.0.0.1:8321/v1",
		Models: []string{"m"}, ContextWindows: map[string]int{"m": 256000},
	})
	require.NoError(t, err)
	require.Equal(t, map[string]int{"m": 256000}, p.ContextWindows)

	// Invalid values are dropped by normalization, never stored.
	bad := map[string]int{"m": 0, "n": -5, "huge": model.MaxReportedContextWindow + 1}
	_, err = service.UpdateProvider(p.ID, service.ProviderPatch{ContextWindows: &bad})
	require.NoError(t, err)
	got, err := service.GetProvider(p.ID)
	require.NoError(t, err)
	require.Nil(t, got.ContextWindows, "non-positive or absurd values are not stored")

	// Set it again, then prove a patch that does not touch it keeps it.
	ok := map[string]int{"m": 256000}
	_, err = service.UpdateProvider(p.ID, service.ProviderPatch{ContextWindows: &ok})
	require.NoError(t, err)
	key := "k2"
	_, err = service.UpdateProvider(p.ID, service.ProviderPatch{APIKey: &key})
	require.NoError(t, err)
	got, _ = service.GetProvider(p.ID)
	require.Equal(t, map[string]int{"m": 256000}, got.ContextWindows)

	// And it is what the turn will look up (snapshot + lookup).
	require.Equal(t, 256000, model.GetProvider(p.ID).ConfiguredContextWindow("m"))
	require.Equal(t, 256000, model.ModelTokenWindowForProvider("m", model.GetProvider(p.ID)))
}

// TestProviderVisionOverridesPersistAndSurvive pins the user's per-model image
// support answers: they persist, survive an unrelated update, and replace the
// whole map when patched.
func TestProviderVisionOverridesPersistAndSurvive(t *testing.T) {
	setupProvidersDB(t)

	p, err := service.CreateProvider(model.Provider{
		Name: "V", Protocol: model.ProviderProtocolOpenAI, BaseURL: "http://127.0.0.1:8331/v1",
		Models: []string{"m", "n"}, VisionOverrides: map[string]bool{"m": true, "n": false},
	})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"m": true, "n": false}, p.VisionOverrides)

	// An unrelated update keeps the map.
	key := "k2"
	_, err = service.UpdateProvider(p.ID, service.ProviderPatch{APIKey: &key})
	require.NoError(t, err)
	got, err := service.GetProvider(p.ID)
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"m": true, "n": false}, got.VisionOverrides)

	// A patch replaces the whole map (explicit false is a real answer).
	next := map[string]bool{"m": false}
	_, err = service.UpdateProvider(p.ID, service.ProviderPatch{VisionOverrides: &next})
	require.NoError(t, err)
	got, _ = service.GetProvider(p.ID)
	require.Equal(t, map[string]bool{"m": false}, got.VisionOverrides)

	// And the in-memory snapshot used by the turn path sees it.
	snap := model.GetProvider(p.ID)
	require.NotNil(t, snap)
	v, ok := snap.VisionOverride("m")
	require.True(t, ok)
	require.False(t, v)
}
