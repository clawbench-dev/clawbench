package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"clawbench/internal/cfgwrite"
	"clawbench/internal/configcenter"
)

// pullConfigCenterAtStartup fetches the enterprise config from the config
// center, merges it over the local raw config (local-only fields protected),
// validates the result and persists it. A failure is returned so startup can
// refuse to continue, as designed.
//
// Returns the merged raw map; nil means no config center is configured.
func pullConfigCenterAtStartup(raw map[string]any, cliURL string) (map[string]any, error) {
	centerURL := strings.TrimSpace(cliURL)
	if centerURL == "" && raw != nil {
		if cc, ok := raw["config_center"].(map[string]any); ok {
			if u, _ := cc["url"].(string); u != "" {
				centerURL = strings.TrimSpace(u)
			}
		}
	}
	if centerURL == "" {
		return raw, nil
	}
	boot, err := configcenter.FetchBootstrap(context.Background(), centerURL, configcenter.DefaultTimeout)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		raw = map[string]any{}
	}
	oldMeta, _ := raw["config_center"].(map[string]any)
	oldURL, _ := oldMeta["url"].(string)
	oldVersion, _ := oldMeta["last_version"].(float64)
	merged, changed := configcenter.Merge(raw, boot.Config)
	if err := configcenter.Validate(merged); err != nil {
		return nil, err
	}
	meta := map[string]any{}
	for k, v := range oldMeta {
		meta[k] = v
	}
	meta["url"] = centerURL
	meta["last_sync_at"] = time.Now().Format(time.RFC3339)
	meta["last_version"] = boot.Version
	delete(meta, "last_error")
	merged["config_center"] = meta
	if changed || oldURL != centerURL || int(oldVersion) != boot.Version {
		if err := cfgwrite.WriteRaw(merged); err != nil {
			return nil, fmt.Errorf("保存配置中心下发的内容失败：%w", err)
		}
	}
	return merged, nil
}
