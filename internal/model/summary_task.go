package model

// SummaryTask identifies one place in the product that asks a "cheap" model to
// read text and produce something short: a title, a suggestion, a translation,
// a set of meeting minutes. 中文里叫「场景」。
//
// Every task used to share one model (the 通用辅助模型). They do not have the
// same needs — a session title wants the fastest model on the install, meeting
// minutes want one that can hold a long context, a translation wants one that is
// good at the target language — so each task may name its own provider/model in
// `helper_model.tasks.<id>`. A task with no entry of its own falls back to
// `helper_model.provider_id` / `.model`, which is what every task used before.
//
// This list is the single source of truth: the settings page, the validator, the
// migration and the lookup all read it. Adding a task = one line here.
type SummaryTask string

const (
	// SummaryTaskTTSSummary compresses an assistant reply into something worth
	// reading aloud. Only used when summarize.tts_backend is "api"/"auto".
	SummaryTaskTTSSummary SummaryTask = "tts_summary"
	// SummaryTaskNextStep is the 「下一步建议」 shown after a turn completes.
	SummaryTaskNextStep SummaryTask = "next_step"
	// SummaryTaskSessionTitle is the auto-rename of a chat session plus the
	// manual 「生成标题」 button.
	SummaryTaskSessionTitle SummaryTask = "session_title"
	// SummaryTaskAppAsk answers a hosted app's AI question (/_ask, /invoke).
	SummaryTaskAppAsk SummaryTask = "app_ask"
	// SummaryTaskMeetingProofread cleans up the transcript before the minutes
	// are written from it.
	SummaryTaskMeetingProofread SummaryTask = "meeting_proofread"
	// SummaryTaskMeetingMinutes writes the minutes of a meeting.
	SummaryTaskMeetingMinutes SummaryTask = "meeting_minutes"
	// SummaryTaskMeetingTitle names a meeting from its minutes.
	SummaryTaskMeetingTitle SummaryTask = "meeting_title"
	// SummaryTaskSTTEnhance feeds context (names, jargon, project files) to the
	// speech recognizer.
	SummaryTaskSTTEnhance SummaryTask = "stt_enhance"
	// SummaryTaskTextTranslate translates issue/PR bodies, table cells and HTML
	// previews.
	SummaryTaskTextTranslate SummaryTask = "text_translate"
	// SummaryTaskMailTranslate translates an email body.
	SummaryTaskMailTranslate SummaryTask = "mail_translate"
)

// SummaryTaskMeta is one row of the scene table: its id, and nothing else.
//
// 显示用的中文名和说明不在这里 —— 它们在 web/src/i18n/locales/*.ts 的
// helperScene* 键里（前端那份清单 web/src/utils/helperModelScenes.ts 与这张
// 表一一对应，有测试比两边的 id）。后端不渲染任何界面文案：中文留在 Go 里
// 会成一份没人读、又必须跟着改的重复拷贝。
type SummaryTaskMeta struct {
	ID SummaryTask
}

// summaryTasks is the display order: the order the user meets these features in,
// roughly chat → speech → translation → housekeeping.
var summaryTasks = []SummaryTaskMeta{
	{ID: SummaryTaskTTSSummary},
	{ID: SummaryTaskNextStep},
	{ID: SummaryTaskSessionTitle},
	{ID: SummaryTaskAppAsk},
	{ID: SummaryTaskMeetingProofread},
	{ID: SummaryTaskMeetingMinutes},
	{ID: SummaryTaskMeetingTitle},
	{ID: SummaryTaskSTTEnhance},
	{ID: SummaryTaskTextTranslate},
	{ID: SummaryTaskMailTranslate},
}

// SummaryTaskOrder returns the task metadata in display order. Callers must not
// mutate the returned slice (it is the package's own backing array).
func SummaryTaskOrder() []SummaryTaskMeta { return summaryTasks }

// SummaryTaskByID looks one task up. ok is false for an unknown id, which is how
// a hand-edited config.yaml typo is rejected instead of silently doing nothing.
func SummaryTaskByID(id SummaryTask) (SummaryTaskMeta, bool) {
	for _, m := range summaryTasks {
		if m.ID == id {
			return m, true
		}
	}
	return SummaryTaskMeta{}, false
}

// SummaryTaskConfig is one task's own choice of model. The zero value means
// "follow the 通用辅助模型", which is the behavior from before per-task models
// existed, so an upgrade changes nothing for a user who never opens the page.
type SummaryTaskConfig struct {
	// ProviderID binds this task to a providers row. nil = 跟随通用辅助模型.
	ProviderID *int64 `yaml:"provider_id,omitempty"`
	// Model is the model name within that provider. Empty = the provider's own
	// default. Meaningful only together with ProviderID.
	Model string `yaml:"model"`
}

// HasOwnBinding reports whether this task names its own provider, i.e. whether it
// runs on its own model rather than the 通用辅助模型.
func (c SummaryTaskConfig) HasOwnBinding() bool { return c.ProviderID != nil }
