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
// center, merges it over the local config (local-only fields protected),
// validates the result and persists it. A failure is returned so startup can
// refuse to continue, as designed.
//
// The read-merge-write runs under the shared config lock via cfgwrite.Update:
// reading config.yaml before taking the lock and then writing the whole file
// would overwrite local fields (port, password, cert_dir) the fleet platform
// changed in between.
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
	merged, err := cfgwrite.Update(func(current map[string]any) (bool, error) {
		oldMeta, _ := current["config_center"].(map[string]any)
		oldURL, _ := oldMeta["url"].(string)
		oldVersion := intValue(oldMeta["last_version"])
		merged, changed := configcenter.Merge(current, boot.Config)
		if err := configcenter.Validate(merged); err != nil {
			return false, err
		}
		if err := configcenter.ValidateEnterprise(merged); err != nil {
			return false, err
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
		write := changed || oldURL != centerURL || oldVersion != boot.Version
		// Hand the merged view back through Update's return value whether or
		// not the file needs rewriting, so the caller's typed decode sees it.
		for k := range current {
			delete(current, k)
		}
		for k, v := range merged {
			current[k] = v
		}
		return write, nil
	})
	if err != nil {
		return nil, fmt.Errorf("保存配置中心下发的内容失败：%w", err)
	}
	return merged, nil
}

func intValue(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}
