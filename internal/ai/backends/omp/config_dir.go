package omp

import (
	"encoding/json"
	"fmt"

	"clawbench/internal/model"
)

// ModelsJSONContent renders the models.json that OMP reads from its agent
// directory.
//
// OMP resolves a model as "<provider>/<model>", so the provider key is ours and
// the picker hands out the prefixed form (ConfigDirAddressPrefix).
//
// Unlike Pi, OMP does NOT expand "$ENV" in apiKey (measured 2026-12-13 on
// 19.5.1: "$CB_KEY", "${CB_KEY}" and "{env:CB_KEY}" all reached the provider as
// literal text and were rejected with 401). It DOES run a leading "!" as a
// command and uses its stdout, so the secret stays in ClawBench's database and
// reaches the file only as a reference.
//
// Registered as model.ProviderEnvSpec.ConfigDirRender.
func ModelsJSONContent(p *model.Provider) ([]byte, error) {
	id := model.ProviderConfigProviderID("omp")
	api := "openai-completions"
	if p.Protocol == model.ProviderProtocolAnthropic {
		api = "anthropic-messages"
	}
	models := model.ProviderModelIDs(p)
	if len(models) == 0 {
		return nil, fmt.Errorf("provider %q has no models", p.Name)
	}
	declared := make([]map[string]any, 0, len(models))
	for _, m := range models {
		declared = append(declared, map[string]any{"id": m, model.ProviderConfigJSONNameKey: m})
	}
	doc := map[string]any{
		"providers": map[string]any{
			id: map[string]any{
				model.ProviderConfigJSONNameKey: "ClawBench " + p.Name,
				"baseUrl":                       p.BaseURL,
				"apiKey":                        "!printenv " + model.ProviderSecretEnvName(),
				"api":                           api,
				"models":                        declared,
			},
		},
	}
	return json.MarshalIndent(doc, "", "  ")
}
