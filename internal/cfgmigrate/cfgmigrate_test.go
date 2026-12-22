package cfgmigrate

import (
	"path/filepath"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsClean(t *testing.T) {
	assert.True(t, IsClean(nil), "a missing file has nothing to clean")
	assert.False(t, IsClean(map[string]any{}))
	assert.False(t, IsClean(map[string]any{ConfigVersionKey: float64(0)}))
	assert.True(t, IsClean(map[string]any{ConfigVersionKey: float64(ConfigVersion)}))
	assert.True(t, IsClean(map[string]any{ConfigVersionKey: float64(ConfigVersion + 1)}),
		"a newer file needs no cleanup")
}

// TestClean_StampsVersion pins the version marker and that a second run is a
// no-op.
func TestClean_StampsVersion(t *testing.T) {
	raw := map[string]any{"port": float64(20000)}
	require.True(t, Clean(raw))
	assert.EqualValues(t, ConfigVersion, raw[ConfigVersionKey])

	assert.False(t, Clean(raw), "cleaning an already-clean file must change nothing")
}

func TestCleanChatNickname(t *testing.T) {
	t.Run("legacy value moves into user.nickname", func(t *testing.T) {
		raw := map[string]any{"chat": map[string]any{"user_nickname": "老板"}}
		Clean(raw)
		user := raw["user"].(map[string]any)
		assert.Equal(t, "老板", user["nickname"])
		assert.NotContains(t, raw["chat"], "user_nickname")
	})

	t.Run("new value wins", func(t *testing.T) {
		raw := map[string]any{
			"chat": map[string]any{"user_nickname": "旧名"},
			"user": map[string]any{"nickname": "新名"},
		}
		Clean(raw)
		assert.Equal(t, "新名", raw["user"].(map[string]any)["nickname"])
		assert.NotContains(t, raw["chat"], "user_nickname")
	})

	t.Run("fallback literal is dropped", func(t *testing.T) {
		raw := map[string]any{"chat": map[string]any{"user_nickname": model.DefaultUserNickname}}
		Clean(raw)
		assert.Nil(t, raw["user"])
		assert.NotContains(t, raw["chat"], "user_nickname")
	})
}

func TestCleanSTT(t *testing.T) {
	raw := map[string]any{
		"stt": map[string]any{
			"provider":          "doubao",
			"base_url":          "http://whisper.local/v1",
			"api_key":           "k-active",
			"model":             "large-v3",
			"resource_id":       "volc.bigasr.auc",
			"language":          "en",
			"alibaba_base_url":  "https://dashscope-intl.aliyuncs.com",
			"alibaba_model":     "paraformer-realtime-8k-v2",
			"enable_itn":        false,
			"enable_punc":       true,
			"enable_ddc":        true,
			"output_zh_variant": "tw",
			"end_window_size":   float64(1200),
			"streaming":         true,
			"chunk_ms":          float64(600),
			"final_recheck":     true,
		},
	}
	require.True(t, Clean(raw))
	stt := raw["stt"].(map[string]any)

	vllm := stt["vllm"].(map[string]any)
	assert.Equal(t, "http://whisper.local/v1", vllm["base_url"])
	assert.Equal(t, "large-v3", vllm["model"])
	assert.EqualValues(t, 600, vllm["chunk_ms"])
	assert.Equal(t, true, vllm["final_recheck"])
	assert.Equal(t, "en", vllm["language"])

	doubao := stt["doubao"].(map[string]any)
	assert.Equal(t, "volc.bigasr.auc", doubao["resource_id"])
	assert.Equal(t, "tw", doubao["output_zh_variant"])
	assert.Equal(t, "k-active", doubao["api_key"], "the ambiguous key goes to the selected engine")
	assert.Equal(t, true, doubao["streaming"])
	assert.Equal(t, false, doubao["enable_itn"])
	assert.NotContains(t, doubao, "language", "doubao auto-detects the language")

	alibaba := stt["alibaba"].(map[string]any)
	assert.Equal(t, "https://dashscope-intl.aliyuncs.com", alibaba["base_url"])
	assert.Equal(t, "paraformer-realtime-8k-v2", alibaba["model"])
	assert.Equal(t, "en", alibaba["language"])
	assert.Equal(t, true, alibaba["enable_punc"])
	assert.NotContains(t, alibaba, "api_key", "an unselected engine must not gain the key")

	for _, key := range legacySTTKeys {
		assert.NotContains(t, stt, key, "legacy key %q must be deleted", key)
	}
	assert.Equal(t, "doubao", stt["provider"])
}

func TestCleanSTT_NewValueWins(t *testing.T) {
	raw := map[string]any{
		"stt": map[string]any{
			"base_url": "http://old/v1",
			"vllm":     map[string]any{"base_url": "http://new/v1"},
		},
	}
	Clean(raw)
	assert.Equal(t, "http://new/v1", raw["stt"].(map[string]any)["vllm"].(map[string]any)["base_url"])
}

func TestCleanSTT_StreamingForVLLMIsDropped(t *testing.T) {
	raw := map[string]any{"stt": map[string]any{"provider": "vllm", "streaming": true}}
	Clean(raw)
	stt := raw["stt"].(map[string]any)
	assert.NotContains(t, stt["vllm"], "streaming", "the vLLM engine has no streaming switch")
	assert.NotContains(t, stt, "streaming")
}

func TestCleanSTT_NoLegacyKeysIsNoOp(t *testing.T) {
	raw := map[string]any{"stt": map[string]any{"provider": "alibaba", "alibaba": map[string]any{"api_key": "sk"}}}
	Clean(raw)
	stt := raw["stt"].(map[string]any)
	assert.Equal(t, map[string]any{"api_key": "sk"}, stt["alibaba"],
		"a config already using the per-engine layout must not be touched")
	assert.NotContains(t, stt, "vllm")
	assert.NotContains(t, stt, "doubao")
}

func TestCleanHelperModel(t *testing.T) {
	t.Run("ai_summary block moves in", func(t *testing.T) {
		raw := map[string]any{
			"ai_summary": map[string]any{
				"provider_id": float64(7),
				"model":       "gpt-4o-mini",
			},
		}
		require.True(t, Clean(raw))
		assert.NotContains(t, raw, "ai_summary")
		hm := raw["helper_model"].(map[string]any)
		assert.EqualValues(t, 7, hm["provider_id"])
		assert.Equal(t, "gpt-4o-mini", hm["model"])
	})

	t.Run("new block wins", func(t *testing.T) {
		raw := map[string]any{
			"ai_summary":   map[string]any{"provider_id": float64(9), "model": "old"},
			"helper_model": map[string]any{"provider_id": float64(3), "model": "new"},
		}
		Clean(raw)
		hm := raw["helper_model"].(map[string]any)
		assert.EqualValues(t, 3, hm["provider_id"])
		assert.Equal(t, "new", hm["model"])
		assert.NotContains(t, raw, "ai_summary")
	})

	t.Run("legacy endpoint block and format are dropped", func(t *testing.T) {
		raw := map[string]any{
			"helper_model": map[string]any{
				"model":  "legacy-model",
				"format": "openai",
				"api":    map[string]any{"base_url": "https://legacy.example/v1", "key": "k"},
			},
		}
		Clean(raw)
		hm := raw["helper_model"].(map[string]any)
		assert.NotContains(t, hm, "api")
		assert.NotContains(t, hm, "format")
		assert.Equal(t, "legacy-model", hm["model"])
	})

	t.Run("transient tasks_cleared is dropped", func(t *testing.T) {
		raw := map[string]any{"helper_model": map[string]any{"tasks_cleared": true}}
		Clean(raw)
		assert.NotContains(t, raw["helper_model"].(map[string]any), "tasks_cleared")
	})

	t.Run("unknown scene names are dropped", func(t *testing.T) {
		raw := map[string]any{
			"helper_model": map[string]any{
				"tasks": map[string]any{
					"session_title": map[string]any{"model": "x"},
					"translate":     map[string]any{"provider_id": float64(2)},
				},
			},
		}
		Clean(raw)
		tasks := raw["helper_model"].(map[string]any)["tasks"].(map[string]any)
		assert.NotContains(t, tasks, "session_title")
		assert.Contains(t, tasks, "translate")
	})
}

func TestCleanSelfImprove(t *testing.T) {
	raw := map[string]any{
		"self_improve": map[string]any{
			"provider_id": float64(9),
			"model":       "cheap-model",
			"enabled":     true,
		},
	}
	require.True(t, Clean(raw))
	section := raw["self_improve"].(map[string]any)
	assert.NotContains(t, section, "provider_id")
	assert.NotContains(t, section, "model")
	assert.Equal(t, true, section["enabled"], "unrelated keys stay")

	tasks := raw["helper_model"].(map[string]any)["tasks"].(map[string]any)
	entry := tasks[string(model.SummaryTaskSelfImprove)].(map[string]any)
	assert.EqualValues(t, 9, entry["provider_id"])
	assert.Equal(t, "cheap-model", entry["model"])
}

func TestCleanSelfImprove_NewSceneWins(t *testing.T) {
	raw := map[string]any{
		"self_improve": map[string]any{"provider_id": float64(9), "model": "old"},
		"helper_model": map[string]any{
			"tasks": map[string]any{
				string(model.SummaryTaskSelfImprove): map[string]any{"provider_id": float64(3), "model": "new"},
			},
		},
	}
	Clean(raw)
	tasks := raw["helper_model"].(map[string]any)["tasks"].(map[string]any)
	entry := tasks[string(model.SummaryTaskSelfImprove)].(map[string]any)
	assert.EqualValues(t, 3, entry["provider_id"])
	assert.Equal(t, "new", entry["model"])
}

func TestCleanSelfImprove_ModelWithoutProviderIsDropped(t *testing.T) {
	raw := map[string]any{"self_improve": map[string]any{"model": "orphan"}}
	Clean(raw)
	assert.Nil(t, raw["helper_model"])
	assert.NotContains(t, raw["self_improve"], "model")
}

func TestCleanTLS(t *testing.T) {
	// 路径由 filepath.Dir 推导，所以期望值也必须是它算出来的那个形式：
	// Windows 上 "/srv/certs" 的父目录是 "\srv\certs"。
	certDir := filepath.Join("srv", "certs")
	raw := map[string]any{
		"tls": map[string]any{
			"enabled":   true,
			"cert_file": filepath.Join(certDir, "fullchain.pem"),
			"key_file":  filepath.Join(certDir, "privkey.pem"),
		},
	}
	Clean(raw)
	tls := raw["tls"].(map[string]any)
	assert.Equal(t, certDir, tls["cert_dir"])
	assert.NotContains(t, tls, "enabled")
	assert.NotContains(t, tls, "cert_file")
	assert.NotContains(t, tls, "key_file")
}

func TestCleanRAG(t *testing.T) {
	raw := map[string]any{
		"rag": map[string]any{
			"ollama_base_url": "http://old-ollama:11434",
			"ollama_model":    "old-model",
			"retention_days":  float64(90),
		},
	}
	Clean(raw)
	rag := raw["rag"].(map[string]any)
	assert.Equal(t, "http://old-ollama:11434", rag["base_url"])
	assert.Equal(t, "old-model", rag["model"])
	assert.NotContains(t, rag, "ollama_base_url")
	assert.NotContains(t, rag, "ollama_model")
	assert.NotContains(t, rag, "retention_days")
}

func TestCleanSkills(t *testing.T) {
	raw := map[string]any{"skills": map[string]any{"dir": "/legacy/skills"}}
	Clean(raw)
	skills := raw["skills"].(map[string]any)
	assert.Equal(t, []any{"/legacy/skills"}, skills["dirs"])
	assert.NotContains(t, skills, "dir")
}

func TestCleanSkills_DirsWins(t *testing.T) {
	raw := map[string]any{"skills": map[string]any{
		"dir":  "/legacy",
		"dirs": []any{"/new/a"},
	}}
	Clean(raw)
	skills := raw["skills"].(map[string]any)
	assert.Equal(t, []any{"/new/a"}, skills["dirs"])
	assert.NotContains(t, skills, "dir")
}

func TestCleanTTS(t *testing.T) {
	raw := map[string]any{"tts": map[string]any{
		"tts_model": "old-model",
		"format":    "mp3",
		"engine":    "edge",
	}}
	Clean(raw)
	tts := raw["tts"].(map[string]any)
	assert.NotContains(t, tts, "tts_model")
	assert.NotContains(t, tts, "format")
	assert.Equal(t, "edge", tts["engine"])
}

func TestCleanWebDAV(t *testing.T) {
	raw := map[string]any{"webdav": map[string]any{"username": "old", "root": "/srv"}}
	Clean(raw)
	dav := raw["webdav"].(map[string]any)
	assert.NotContains(t, dav, "username")
	assert.Equal(t, "/srv", dav["root"])
	// 配了目录却没写 enabled 的老配置：补 enabled: false，升级不会把共享
	// 悄悄打开。读配置的代码因此只需要看 enabled 一个字段。
	assert.Equal(t, false, dav["enabled"])
}

func TestCleanWebDAV_PinsOldShareOff(t *testing.T) {
	t.Run("root without enabled becomes an explicit off", func(t *testing.T) {
		raw := map[string]any{"webdav": map[string]any{"root": "/srv"}}
		assert.True(t, cleanWebDAV(raw))
		assert.Equal(t, false, raw["webdav"].(map[string]any)["enabled"])
	})

	t.Run("an explicit enabled is never touched", func(t *testing.T) {
		raw := map[string]any{"webdav": map[string]any{"root": "/srv", "enabled": true}}
		assert.False(t, cleanWebDAV(raw))
		assert.Equal(t, true, raw["webdav"].(map[string]any)["enabled"])
	})

	t.Run("no root means no pin", func(t *testing.T) {
		raw := map[string]any{"webdav": map[string]any{}}
		assert.False(t, cleanWebDAV(raw))
		assert.NotContains(t, raw["webdav"].(map[string]any), "enabled")
	})
}

func TestCleanPush(t *testing.T) {
	t.Run("enabled true derives push_mode when unset", func(t *testing.T) {
		raw := map[string]any{"dingtalk": map[string]any{"enabled": true}}
		Clean(raw)
		assert.Equal(t, "dingtalk", raw["push_mode"])
		assert.NotContains(t, raw["dingtalk"], "enabled")
	})

	t.Run("explicit push_mode wins", func(t *testing.T) {
		raw := map[string]any{
			"push_mode": "feishu",
			"dingtalk":  map[string]any{"enabled": true},
			"feishu":    map[string]any{"enabled": true},
		}
		Clean(raw)
		assert.Equal(t, "feishu", raw["push_mode"])
		assert.NotContains(t, raw["dingtalk"], "enabled")
		assert.NotContains(t, raw["feishu"], "enabled")
	})

	t.Run("enabled false leaves push_mode alone", func(t *testing.T) {
		raw := map[string]any{"dingtalk": map[string]any{"enabled": false}}
		Clean(raw)
		assert.Nil(t, raw["push_mode"])
		assert.NotContains(t, raw["dingtalk"], "enabled")
	})
}

func TestCleanPortForward(t *testing.T) {
	raw := map[string]any{"port_forward": map[string]any{
		"enabled":   true,
		"port":      float64(2222),
		"transport": "both",
	}}
	Clean(raw)
	pf := raw["port_forward"].(map[string]any)
	assert.NotContains(t, pf, "enabled")
	assert.Equal(t, model.TransportH2, pf["transport"])
	assert.EqualValues(t, 2222, pf["port"])
}

func TestCleanForge(t *testing.T) {
	raw := map[string]any{"forge": map[string]any{
		"credentials": map[string]any{
			"https://gitlab.internal": "glpat-url",
			"gitlab.internal":         "glpat-bare",
			"":                        "orphan",
		},
		"schemes": map[string]any{"HTTPS://GitLab.Internal/": "https"},
	}}
	Clean(raw)
	forge := raw["forge"].(map[string]any)
	creds := forge["credentials"].(map[string]any)
	require.Len(t, creds, 1, "two spellings collapse to one, and an unusable key is dropped")
	assert.Equal(t, "glpat-bare", creds["gitlab.internal"], "the first key in sorted order wins")
	schemes := forge["schemes"].(map[string]any)
	assert.Equal(t, "https", schemes["gitlab.internal"])
}

func TestCleanSummarize(t *testing.T) {
	t.Run("a removed agent backend is dropped", func(t *testing.T) {
		raw := map[string]any{"summarize": map[string]any{"tts_backend": "claude"}}
		Clean(raw)
		assert.Nil(t, raw["summarize"], "an emptied summarize section is removed whole")
	})

	t.Run("a valid backend survives", func(t *testing.T) {
		raw := map[string]any{"summarize": map[string]any{"tts_backend": "api"}}
		Clean(raw)
		assert.Equal(t, "api", raw["summarize"].(map[string]any)["tts_backend"])
	})

	t.Run("legacy endpoint keys are deleted", func(t *testing.T) {
		raw := map[string]any{"summarize": map[string]any{
			"tts_backend": "auto",
			"api":         map[string]any{"base_url": "https://old.example/v1", "key": "k"},
			"backend":     "simple",
			"model":       "old-model",
			"tts_api":     map[string]any{"base_url": "https://old2.example/v1"},
			"tts_model":   "old-model",
		}}
		Clean(raw)
		sum := raw["summarize"].(map[string]any)
		for _, key := range []string{"api", "backend", "model", "tts_api", "tts_model"} {
			assert.NotContains(t, sum, key)
		}
		assert.Equal(t, "auto", sum["tts_backend"], "the live key survives")
	})
}

func TestCleanAppearance(t *testing.T) {
	raw := map[string]any{"appearance": map[string]any{
		"panel_opacity":     float64(0.75),
		"wallpaper_enabled": true,
		"wallpaper_file":    "background.jpg",
		"wallpaper_mode":    "local",
		"local": map[string]any{
			"items":    []any{map[string]any{"file": "background.jpg"}},
			"selected": "background.jpg",
		},
		"bing": map[string]any{
			"enabled": true,
			"mkt":     "zh-CN",
			"file":    "bing-20261216.jpg",
		},
	}}
	Clean(raw)
	app := raw["appearance"].(map[string]any)
	for _, key := range []string{"panel_opacity", "wallpaper_enabled", "wallpaper_file", "wallpaper_mode"} {
		assert.NotContains(t, app, key)
	}
	local := app["local"].(map[string]any)
	assert.NotContains(t, local, "selected")
	assert.Len(t, local["items"], 1, "the gallery manifest is a shared resource and stays")
	bing := app["bing"].(map[string]any)
	assert.NotContains(t, bing, "enabled")
	assert.NotContains(t, bing, "mkt")
	assert.Equal(t, "bing-20261216.jpg", bing["file"], "the Bing cache stays")
}

func TestCleanRAGEnabled(t *testing.T) {
	raw := map[string]any{"rag": map[string]any{"enabled": false, "vector_enabled": false}}
	Clean(raw)
	rag := raw["rag"].(map[string]any)
	assert.NotContains(t, rag, "enabled")
	assert.Equal(t, false, rag["vector_enabled"])
}

// kb 的四个自动注入键随「聊天自动注入」一起退休：自动注入整套已移除，
// 知识库检索改由智能体自己调 MCP 工具完成。
func TestCleanKBInjectKeys(t *testing.T) {
	raw := map[string]any{
		"kb": map[string]any{
			"enabled":               true,
			"auto_inject":           true,
			"inject_top_n":          float64(4),
			"inject_max_chars":      float64(2000),
			"inject_min_similarity": 0.35,
			"max_file_mb":           float64(50),
		},
	}
	require.True(t, Clean(raw))
	kb := raw["kb"].(map[string]any)
	for _, key := range []string{"auto_inject", "inject_top_n", "inject_max_chars", "inject_min_similarity"} {
		assert.NotContains(t, kb, key, "%s 应被清洗掉", key)
	}
	// 其余 kb 键与其它段不受影响。
	assert.Equal(t, true, kb["enabled"])
	assert.EqualValues(t, 50, kb["max_file_mb"])
	assert.False(t, Clean(raw), "清洗过一次后再跑不应再改")
}

// 记忆注入不再有字数上限：老配置里的 memory_inject_limit 要删掉，
// 其余 self_improve 键原样保留。
func TestCleanSelfImproveMemoryInjectLimit(t *testing.T) {
	raw := map[string]any{
		"self_improve": map[string]any{
			"enabled":               true,
			"memory_inject_enabled": true,
			"memory_inject_limit":   float64(1500),
			"memory_max_entries":    float64(100),
		},
	}
	require.True(t, Clean(raw))
	si := raw["self_improve"].(map[string]any)
	assert.NotContains(t, si, "memory_inject_limit")
	assert.Equal(t, true, si["memory_inject_enabled"])
	assert.EqualValues(t, 100, si["memory_max_entries"])
	assert.False(t, Clean(raw), "清洗过一次后再跑不应再改")
}

func TestCleanDeadSections(t *testing.T) {
	raw := map[string]any{
		"proxy":        map[string]any{"enabled": true},
		"ssh":          map[string]any{"enabled": true, "port": float64(20020)},
		"frp":          map[string]any{"enabled": true, "token": "t"},
		"notification": map[string]any{"channel": "wechat_clawbot"},
		"log_dir":      ".clawbench/logs",
		"skills":       map[string]any{"enabled": false, "dirs": []any{"/a"}},
		"port":         float64(20000),
	}
	Clean(raw)
	for _, key := range []string{"proxy", "ssh", "frp", "notification", "log_dir"} {
		assert.NotContains(t, raw, key, "the dead section %q must be deleted", key)
	}
	skills := raw["skills"].(map[string]any)
	assert.NotContains(t, skills, "enabled")
	assert.Equal(t, []any{"/a"}, skills["dirs"], "live keys in the same section stay")
	assert.EqualValues(t, 20000, raw["port"], "unrelated top-level keys stay")
}

// TestClean_FullUpgradeFile is the end-to-end guard: a file carrying every old
// spelling comes out clean, and nothing old survives.
func TestClean_FullUpgradeFile(t *testing.T) {
	raw := map[string]any{
		"port": float64(20000),
		"chat": map[string]any{"user_nickname": "老板", "page_size": float64(20)},
		"ai_summary": map[string]any{
			"provider_id": float64(5),
			"model":       "gpt-4o-mini",
		},
		"self_improve": map[string]any{"provider_id": float64(6), "model": "cheap", "enabled": true},
		"tls":          map[string]any{"enabled": true, "cert_file": filepath.Join("srv", "tls", "fullchain.pem"), "key_file": filepath.Join("srv", "tls", "privkey.pem")},
		"rag":          map[string]any{"ollama_base_url": "http://o:11434", "ollama_model": "m", "retention_days": float64(1)},
		"skills":       map[string]any{"dir": "/legacy/skills"},
		"tts":          map[string]any{"tts_model": "x", "format": "mp3", "engine": "edge"},
		"webdav":       map[string]any{"username": "old", "root": "/srv"},
		"dingtalk":     map[string]any{"enabled": true, "app_key": "k"},
		"feishu":       map[string]any{"enabled": false, "app_id": "a"},
		"port_forward": map[string]any{"enabled": true, "transport": "both"},
		"stt": map[string]any{
			"provider":  "doubao",
			"api_key":   "k",
			"base_url":  "http://w/v1",
			"streaming": true,
		},
		"session":   map[string]any{"archive_retention_enabled": true, "archive_retention_days": float64(30)},
		"summarize": map[string]any{"tts_backend": "codex"},
		"appearance": map[string]any{
			"wallpaper_enabled": true,
			"local":             map[string]any{"selected": "background.jpg"},
		},
		"proxy": map[string]any{"enabled": true},
		"frp":   map[string]any{"token": "t"},
		"ssh":   map[string]any{"enabled": true},
	}
	require.True(t, Clean(raw))
	assert.EqualValues(t, ConfigVersion, raw[ConfigVersionKey])

	assert.NotContains(t, raw, "ai_summary")
	assert.Equal(t, "老板", raw["user"].(map[string]any)["nickname"])
	assert.NotContains(t, raw["chat"], "user_nickname")
	assert.NotContains(t, raw["session"], "archive_retention_enabled")
	assert.NotContains(t, raw["session"], "archive_retention_days")
	assert.NotContains(t, raw["rag"], "ollama_base_url")
	assert.NotContains(t, raw["rag"], "retention_days")
	assert.NotContains(t, raw["skills"], "dir")
	assert.NotContains(t, raw["tls"], "enabled")
	assert.Equal(t, filepath.Join("srv", "tls"), raw["tls"].(map[string]any)["cert_dir"])
	assert.NotContains(t, raw["tts"], "tts_model")
	assert.NotContains(t, raw["webdav"], "username")
	assert.NotContains(t, raw["dingtalk"], "enabled")
	assert.NotContains(t, raw["feishu"], "enabled")
	assert.Equal(t, "dingtalk", raw["push_mode"])
	assert.NotContains(t, raw["port_forward"], "enabled")
	assert.Equal(t, model.TransportH2, raw["port_forward"].(map[string]any)["transport"])
	assert.Nil(t, raw["summarize"], "an emptied summarize section is removed whole")
	assert.NotContains(t, raw["appearance"], "wallpaper_enabled")
	assert.NotContains(t, raw["appearance"].(map[string]any)["local"], "selected")
	assert.NotContains(t, raw, "proxy")
	assert.NotContains(t, raw, "frp")
	assert.NotContains(t, raw, "ssh")
	assert.NotContains(t, raw["stt"], "base_url")
	assert.NotContains(t, raw["stt"], "api_key")
	assert.NotContains(t, raw["stt"], "streaming")
	// Unrelated keys survive untouched.
	assert.EqualValues(t, 20000, raw["port"])
	assert.EqualValues(t, 20, raw["chat"].(map[string]any)["page_size"])
}
