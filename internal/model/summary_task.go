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
	// SummaryTaskAutoRename 自动命名：会话标题（自动改名 + 手动「生成标题」）和
	// 会议标题（从纪要起名）共用一份配置。两者都是「给一段内容起个短名字」,
	// 用的是同一类提示词，没必要分两个模型配两遍。
	SummaryTaskAutoRename SummaryTask = "auto_rename"
	// SummaryTaskAppAsk 顺便问问：应用页面上问 AI 的那个功能（/_ask, /invoke）。
	SummaryTaskAppAsk SummaryTask = "app_ask"
	// SummaryTaskMeetingMinutes 会议纪要：写纪要，也在写之前给逐字稿除错 ——
	// 校对和纪要是同一段活的上下两步，共用一份配置。
	SummaryTaskMeetingMinutes SummaryTask = "meeting_minutes"
	// SummaryTaskSTTEnhance feeds context (names, jargon, project files) to the
	// speech recognizer.
	SummaryTaskSTTEnhance SummaryTask = "stt_enhance"
	// SummaryTaskTranslate 翻译：文本（议题/合并请求/表格/网页预览）、邮件正文、
	// PDF 译文走同一个配置。它们要的东西是一回事 —— 把一段文字完整换一种语言，
	// 而且输出不许截断 —— 所以不给它们各配一个模型，免得用户要配两遍、还可能
	// 配成两个不一样的。
	SummaryTaskTranslate SummaryTask = "translate"
	// SummaryTaskSelfImprove 自我提升：夜间把已归档 / 已删除的会话交给学习智能体
	// 整理成记忆与技能。这一条就是「自我提升模型」—— 整理是后台批量活，用便宜
	// 模型就够了，所以它跟其它小模型干的活一样在这里配；没配就跟随通用辅助模型。
	//
	// 它曾经是 self_improve 自己的两个字段（provider_id + model），那两个是同一
	// 件事的两半：都写着「留空 = 通用辅助模型」，却要分两行选。
	SummaryTaskSelfImprove SummaryTask = "self_improve"
	// SummaryTaskSMSSummary compresses a completed webhook notification into an
	// SMS-sized summary. Only used when the webhook template asks for
	// {{sms_summary}}.
	SummaryTaskSMSSummary SummaryTask = "sms_summary"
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
	{ID: SummaryTaskAutoRename},
	{ID: SummaryTaskAppAsk},
	{ID: SummaryTaskMeetingMinutes},
	{ID: SummaryTaskSTTEnhance},
	{ID: SummaryTaskTranslate},
	{ID: SummaryTaskSelfImprove},
	{ID: SummaryTaskSMSSummary},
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
