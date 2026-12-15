package model

import "log/slog"

// 一次性迁移：self_improve 自己的 model / provider_id → helper_model.tasks.self_improve
//
// 「自我提升模型」原来是 self_improve 下面的两个字段（provider_id + model），
// 现在它是辅助模型的一个场景（见 summary_task.go 的 SummaryTaskSelfImprove）。
// 两处说的是同一件事，留着两套写法只会让用户配两遍、还配成两个不一样的。
//
// 和 MigrateLegacySTT / MigrateLegacyHelperModel 一样：加载时搬一次，写配置
// 时删掉旧键。旧字段的类型化成员已经不存在，yaml.Unmarshal 会静默丢掉它们，
// 不搬就等于升级后「明明配过整理模型，却变成跟随通用辅助模型」。

// legacySelfImproveModelKeys 是改名前的两个旧键。
var legacySelfImproveModelKeys = []string{"provider_id", "model"}

// MigrateLegacySelfImproveModel moves `self_improve.provider_id` / `.model` into
// `helper_model.tasks.self_improve`, in place on cfg.
//
// It reads the raw map rather than cfg because the typed struct no longer has
// the old fields. A task entry already present wins: that is the new spelling,
// and an old key left behind by a hand edit must not overwrite it.
//
// presence is updated with the new path so ApplyDefaults does not treat a real
// migration as "the user never wrote this key".
func MigrateLegacySelfImproveModel(raw map[string]any, cfg *Config, presence map[string]bool) {
	section, ok := raw["self_improve"].(map[string]any)
	if !ok || len(section) == 0 {
		return
	}
	// The new spelling already exists → it is what runs now.
	if cfg.HelperModel.Tasks != nil {
		if _, exists := cfg.HelperModel.Tasks[SummaryTaskSelfImprove]; exists {
			return
		}
	}
	pid := int64(0)
	if v, ok := section["provider_id"].(float64); ok && v > 0 {
		pid = int64(v)
	}
	modelName, _ := section["model"].(string)
	// Nothing to move: an empty pair means "follow the general helper model",
	// which is exactly what the missing task entry already means.
	//
	// A model name WITHOUT a provider is also nothing to move: a scene entry
	// only counts when it names a provider (ResolveHelperModelConfig falls back
	// to the general model otherwise, and a bare model id would be sent to
	// whatever provider the built-in agent happens to be bound to). Keeping it
	// would leave a half-configured entry that looks effective but never is.
	if pid == 0 {
		if modelName != "" {
			slog.Warn("dropping legacy self_improve.model without a provider_id: a helper-model scene needs a provider",
				"model", modelName)
		}
		return
	}
	if cfg.HelperModel.Tasks == nil {
		cfg.HelperModel.Tasks = make(map[SummaryTask]SummaryTaskConfig, 1)
	}
	id := pid
	cfg.HelperModel.Tasks[SummaryTaskSelfImprove] = SummaryTaskConfig{ProviderID: &id, Model: modelName}
	markPresence(presence, "helper_model.tasks.self_improve.provider_id")
	markPresence(presence, "helper_model.tasks.self_improve.model")
}

// DropUnknownHelperModelTasks removes scene entries under
// `helper_model.tasks` whose id is not in SummaryTaskOrder(), in place on cfg.
//
// Intermediate development builds used scene names that no longer exist
// (text_translate, mail_translate, session_title, …). yaml.Unmarshal happily
// keeps them in the map, where GET hides them, resolution never reads them, and
// a merge-write copies them back forever. Dropping them at load (with a log
// line) keeps the file and the scene table in agreement.
func DropUnknownHelperModelTasks(cfg *Config) {
	if len(cfg.HelperModel.Tasks) == 0 {
		return
	}
	for id := range cfg.HelperModel.Tasks {
		if _, known := SummaryTaskByID(id); !known {
			slog.Warn("dropping unknown helper_model.tasks scene", "scene", string(id))
			delete(cfg.HelperModel.Tasks, id)
		}
	}
	if len(cfg.HelperModel.Tasks) == 0 {
		cfg.HelperModel.Tasks = nil
	}
}

// DropLegacySelfImproveModelKeys removes the old `self_improve.provider_id` /
// `.model` keys from the generic config map, in place.
//
// The write path merges a patch into the existing file, so without this the old
// keys would survive forever and a hand-edit of one would look effective while
// nothing reads it — the same trap DropLegacySTTKeys exists for.
func DropLegacySelfImproveModelKeys(raw map[string]any) {
	section, ok := raw["self_improve"].(map[string]any)
	if !ok {
		return
	}
	for _, k := range legacySelfImproveModelKeys {
		delete(section, k)
	}
}
