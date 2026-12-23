package model

// ResolveHelperModelConfig returns the auxiliary-model configuration ONE task
// should use (场景 → 用哪个模型).
//
// Precedence, in order:
//
//  1. the task's own entry in `helper_model.tasks.<id>` — 用户给这个场景单独配的,
//  2. `helper_model` 本身 — 通用辅助模型，所有场景的兜底。
//
// An empty result means "nothing is configured": NewAISummarizer returns nil and
// the caller reports its own "no model" error, exactly as before.
func ResolveHelperModelConfig(task SummaryTask) HelperModelConfig {
	if own := taskBinding(task); own.ProviderID != nil {
		return HelperModelConfig{ProviderID: own.ProviderID, Model: own.Model}
	}
	general := ConfigInstance.HelperModel
	general.Tasks = nil
	return general
}

// taskBinding returns this task's own entry, or the zero value when it has none.
func taskBinding(task SummaryTask) SummaryTaskConfig {
	if ConfigInstance.HelperModel.Tasks == nil {
		return SummaryTaskConfig{}
	}
	return ConfigInstance.HelperModel.Tasks[task]
}

// TaskBinding is taskBinding, exported for the settings page: it needs to show
// whether a scene has its own model or is following the general one.
func TaskBinding(task SummaryTask) SummaryTaskConfig { return taskBinding(task) }

// HelperModelModelFor resolves the model id one task should request.
func HelperModelModelFor(task SummaryTask) string {
	return ResolveHelperModelConfig(task).SummaryModel()
}

// HelperModelConfiguredFor reports whether one task has a usable endpoint.
func HelperModelConfiguredFor(task SummaryTask) bool {
	return ResolveHelperModelConfig(task).SummaryConfigured()
}

// ClearHelperModelTasks 清空所有场景的单独配置，让它们全部回到通用辅助模型。
//
// 这是「一键全部用同一个」的实现：清掉每个场景各自的选择，它们就都回到通用
// 辅助模型的默认值。刻意用「清空」而不是「把某模型赋值给每个场景」——后者会
// 让用户在页面上看到的每一行都变成"单独配了"，而实际上他没有逐个选过。
func ClearHelperModelTasks() {
	ConfigInstance.HelperModel.Tasks = nil
}

// SetHelperModelTask writes one task's own binding. providerID == nil clears it
// (back to 跟随通用辅助模型).
func SetHelperModelTask(task SummaryTask, providerID *int64, model string) {
	if providerID == nil {
		if ConfigInstance.HelperModel.Tasks != nil {
			delete(ConfigInstance.HelperModel.Tasks, task)
		}
		return
	}
	if ConfigInstance.HelperModel.Tasks == nil {
		ConfigInstance.HelperModel.Tasks = make(map[SummaryTask]SummaryTaskConfig, len(summaryTasks))
	}
	pid := *providerID
	ConfigInstance.HelperModel.Tasks[task] = SummaryTaskConfig{ProviderID: &pid, Model: model}
}

// HelperModelTaskCount returns how many tasks have their own model. The settings
// page shows it ("已单独配 2 / 10").
func HelperModelTaskCount() int {
	n := 0
	for _, m := range summaryTasks {
		if taskBinding(m.ID).ProviderID != nil {
			n++
		}
	}
	return n
}
