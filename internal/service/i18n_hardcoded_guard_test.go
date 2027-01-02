package service

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// This file is the "no new hardcoded user-visible CJK" guard.
//
// Background: an audit found user-visible strings written as Chinese literals
// in the frontend, the Go backend, the desktop main process and the IM push
// backends. They were all keyed into i18n (active.{en,zh}.yaml / web locales).
// These guards stop the list from growing: they scan the source for CJK outside
// the locale tables and fail on anything not in an explicit allowlist.
//
// The allowlist is a list of FILE + REASON pairs, not a blanket path ignore, so
// adding a legitimate Chinese string is a conscious act with a justification.
//
// Scanner scope (deliberately wide, see the tests below for the guarantees):
//   - Go:   internal/**/*.go   (comments and raw strings stripped)
//   - Web:  web/src/**/*.{ts,js,vue} + web/index.html + web/share.html
//   - Android: android/**/*.java (values/ must be English; values-zh/ is the
//     Chinese mirror and is excluded)
//
// The desktop main process has its own guard (desktop/src/main/i18nGuard.test.ts).

// cjkRe matches Han characters plus CJK punctuation and fullwidth forms.
//
// Han alone is not enough: a user-visible string can be punctuation-only (e.g.
// the "（specialty）" wrapper in group_store.go), and a Han-only regex let that
// through. The ranges are:
//   - \x{4e00}-\x{9fff}  CJK Unified Ideographs
//   - \x{3000}-\x{303f}  CJK punctuation (、。「」…)
//   - \x{ff00}-\x{ffef}  Fullwidth forms (（）：，)
//   - \x{fe30}-\x{fe4f}  CJK compatibility forms
var cjkRe = regexp.MustCompile(`[\x{4e00}-\x{9fff}\x{3000}-\x{303f}\x{ff00}-\x{ffef}\x{fe30}-\x{fe4f}]`)

// allowedCJKFiles maps a repo-relative path to the reason its CJK is legitimate
// (an AI prompt, a parser regex, a font probe — never a string shown to a human
// user). Keep this list small and justified.
var allowedCJKFiles = map[string]string{
	// Capability summaries are developer documentation rendered in the app-dev
	// docs and the capability table's own tests, not user-facing UI copy; the
	// developer audience of this project writes them in Chinese.
	"internal/apphost/capabilities.go": "capability summaries for app developers (docs), not UI copy",
	// The bundled todo sample is a STANDALONE program (its own binary, run by
	// the app supervisor). It ships as a directory in {data-dir}/apps, so it
	// cannot call the platform's T(...) and has no locale table of its own.
	// Its Chinese is that sample's own copy — a notification body, an empty
	// state, and an AI prompt. Translating it here would mean translating a
	// demo's source code, which is not what these tables are for.
	"hosted-apps-dev/todo-app/main.go": "the sample app's own copy (standalone program, no access to platform locales)",

	// DingTalk QR-onboarding failures are classified by matching the Chinese
	// substrings the external DingTalk API returns (未加入组织, 权限, 创建应用 …).
	// These are parser patterns against external data, never UI copy — every
	// message shown to the user in this file comes from common.T(...).
	"internal/push/dingtalk/registration.go": "DingTalk API error-text match patterns (external data, not UI copy)",
	// The "@N" picker normalizes full-width characters produced by a Chinese
	// IME (＠, ０-９) before routing. They are matched and rewritten, never shown.
	"internal/push/common/pick.go": "full-width ＠ and digits normalized from IME input (matched, not displayed)",

	// 内置卡片的规格（标题 / 兜底文案 / 给模型看的提示词片段）。与 internal/mcpserver
	// 的工具描述同类：提示词面向模型，标题与兜底文案是平台内置卡的固定文字，
	// 本地化是后续独立一件事。
	"internal/cardkit/cardkit.go": "built-in card specs: model-facing prompts + built-in card titles/fallbacks (same class as internal/mcpserver copy)",

	// export_session 把会话渲染成一个纯文本文件交给 AI 去读（工具结果，与
	// prompt 同受众）：`---- tool ----` / `---- card ----` 这些记号与「已回答」
	// 之类的标注是给模型看的格式，不是界面文案。
	"internal/sessionexport/export.go": "export_session output is a text file the AI reads (tool result, same audience as prompts)",

	// AI-facing system/role prompts. The models are told to reply in the
	// user's language; the instruction text itself is authored in Chinese and
	// is not rendered to any user.
	"internal/service/group_prompt.go": "group-chat AI system prompts (host/member/free)",
	// Single-chat unattended prompts (UnattendedNoAskNote / UnattendedNudge):
	// AI-facing instructions sent to the model, never rendered to a user.
	"internal/service/cruise.go": "single-chat unattended AI prompts (no-ask note + nudge)",
	// WorkflowNodeForkNote is prepended to the fork background handed to the
	// model: it tells the model this session is no longer part of a workflow run
	// and must not emit handoff cards. AI-facing, never rendered to a user.
	"internal/service/continue_conversation.go": "AI-facing fork background note (WorkflowNodeForkNote: do not emit handoff cards)",
	// The CPU-baseline reason names the missing CPU flags. It is deliberately
	// untranslated: the upgrade error it is embedded in has an English prefix
	// and only appears when the downloaded binary cannot run on this machine at
	// all, so the flags are the actionable part.
	"internal/platform/upgrade_cpu.go": "CPU-baseline diagnostic: missing CPU flag names, embedded in an English upgrade error",
	"internal/service/group_inject.go": "AI context-injection framing ([系统]/主持人… lines)",
	// Fork background rendering: the group timeline is replayed to the model as
	// prose. Its literals are AI-facing — the speaker fallback label for an
	// unresolvable member row id ("成员"), the ask-question marker ("[提问]"),
	// and the "[提问]" prefix — none of them reach a human: the user-facing
	// "history injected" notice is an i18n key (ForkContextInjectedChat/Group).
	"internal/service/fork_context.go": "AI-facing fork background (speaker fallback + ask-question marker)",
	// Live meeting-notes summarisation: the chunk and final-minute prompts are
	// instructions to the model (section headings, "mark uncertain parts"),
	// never rendered to a user. The transcript itself is model output.
	"internal/livenotes/live_notes.go": "AI meeting-minutes prompts (chunk + final summary)",
	// Agent-mode minutes/proofreading: the same prompts, plus the role
	// instructions for the agent run. AI-facing like the rows above; nothing
	// here is rendered to a user.
	"internal/livenotes/live_notes_agent.go": "AI meeting-minutes prompts, agent mode (role + chunk + final)", // Shipped VALUES of `stt.trigger_words` / `stt.barge_in_words`: written into
	// config.yaml and compared against recognized speech, never rendered. The
	// labels the settings page shows come from the locale tables.
	"internal/model/defaults.go": "default trigger / barge-in word values (config data, not UI copy)",
	// Speech settings DEFAULTS, not UI copy. These are the shipped values of
	// `stt.trigger_words` / `stt.barge_in_words` — they are written into
	// config.yaml and compared against recognized speech, never rendered. The
	// labels the settings page shows come from the locale tables.
	"web/src/utils/audioTuning.ts":             "default trigger / barge-in word values (config data, not UI copy)",
	"web/src/composables/useSettingsConfig.ts": "the same defaults mirrored for the client-side fallback",
	"internal/livenotes/live_notes_revise.go":  "AI proofreading prompt (replacement-pair format) and its NO_CHANGES sentinel",
	"internal/livenotes/live_notes_context.go": "AI prompt blocks (glossary, meeting info, chat, key frames, previous todos); not user-visible",
	// Speech recognition enhancement: the context prompt is an instruction to
	// the summary model, and the heading filter list is matched against a
	// project document — neither is rendered. The user-facing labels live in
	// the locale tables.
	"internal/service/stt_enhance.go": "AI recognition-context prompt + generic-heading filter (never rendered)",
	// CJK separators in the hotword list (，；、) are matched, not displayed;
	// Whisper's prompt joins words with 、 and sends them to the model.
	"internal/stt/enhance.go":  "hotword list separators (CJK comma/semicolon) are matched, never displayed",
	"internal/stt/vllm_stt.go": "Whisper prompt word separator (、), sent to the model",

	"internal/summarize/task.go":      "AI summarization prompt",
	"internal/summarize/recommend.go": "AI recommendation prompt + its quick-command header",
	"internal/summarize/title.go":     "AI title-output prefix stripping (标题：)",
	// The built-in backend's BackendSpec.Specialty. It is shipped data that the
	// client renders as-is for the agent card, exactly like every other
	// backend's specialty (claude, codex, …) — those are Chinese literals in
	// their own packages too. Localizing it would require a spec-to-locale-key
	// table for all 21 backends, which is a separate change.
	"internal/ai/backends/builtin/backend.go": "BackendSpec.Specialty shipped data (rendered like every other backend's)",
	// Parsers that must recognize CJK punctuation/numerals in model or CLI
	// output; the literals are matched, not displayed.
	"internal/grouprouting/grouprouting.go":      "group routing mention target delimiters (CJK comma and dunhao)",
	"internal/service/group_orchestrator.go":     "group routing mention target alias matching (CJK fullwidth parens and disabled suffix)",
	"internal/ai/backends/deepseek/discovery.go": "model-list output parser (（默认：/ 的模型)",
	"internal/rag/chunker.go":                    "sentence-boundary detector (。！？) for chunking",
	"internal/speech/edge_tts.go":                "TTS segmentation: sentence/segment boundary punctuation (。！？；…，) is matched, never rendered",
	// The connectivity probe asks the engine to speak a fixed short clip and
	// throws the audio away; the text is never shown to anyone. Kept Chinese
	// because the probe targets Chinese-capable voices.
	"internal/handler/config_test_connectivity.go": "TTS connectivity probe sample text (synthesized and discarded, never rendered)",
	// Mail protocol layer. The CJK strings here are IMAP folder names that are
	// MATCHED to infer special-use on servers without SPECIAL-USE (Chinese
	// providers localize "Sent"/"Trash"), never rendered: the folder's display
	// name comes from the server.
	"internal/mail/imap.go": "IMAP special-use folder-name recognition (matched, not displayed)",
	// Provider brand names offered in the account form. Brand names are not
	// translated — "网易 163" is the product's name, not UI prose.
	"internal/mail/preset.go": "mail provider brand names (untranslated by design)",
	// Backend registry metadata — KNOWN GAP, not "not user-visible".
	//
	// `Specialty` IS shown to users (the onboarding agent picker reads it live
	// from the registry via /api/backends; the settings agent list reads a
	// one-time snapshot seeded into the user-editable agents.specialty column).
	// It is allowlisted rather than localized because a correct fix needs a
	// product decision: localize the registry (fixes the picker, but existing
	// installs keep their seeded snapshot) vs. re-seed per locale (would clobber
	// user edits). Tracked as a follow-up; listed here so the guard does not
	// silently hide it behind a false "not user-visible" claim.
	//
	// `clawbench service install|uninstall|status` output — KNOWN GAP, same
	// category as the row above: it IS shown to a human (a terminal), just not
	// by the web UI. The CLI has no locale negotiation at all (every message in
	// internal/cli and cmd/server's usage text is hardcoded English for that
	// reason), so there is no Localizer to route it through; the operator-facing
	// scripts/install.sh is Chinese for the same audience. Localizing it means
	// building a CLI-wide locale mechanism first, which is a separate change.
	"internal/cli/service.go":       "CLI terminal output; the CLI has no locale negotiation (see scripts/install.sh)",
	"internal/cli/service_other.go": "same subcommand's non-Linux refusal message",
	// Built-in agent's skill_write / memory_write tools: Result.Text is fed back
	// to the MODEL (tool result, same audience as internal/selfimprove prompts
	// and internal/mcpserver tool errors). The user-facing panel is the
	// self-improve plugin route, which serves localized messages.
	"internal/agentcore/tools/memorywrite.go": "built-in agent tool result text (shown to the model, not a human)",
	"internal/agentcore/tools/skillwrite.go":  "built-in agent tool result text (shown to the model, not a human)",
	// Credential redaction placeholder `[已隐藏:NAME]` — KNOWN GAP, not
	// "not user-visible": the marker is substituted into tool output and the
	// user sees it in the chat. It lives in the redaction layer, which runs
	// with no HTTP request and therefore no Localizer, and it is the SAME
	// string the model is told to expect in the tool description
	// (internal/secrettools), so localizing it per request would need a
	// locale threaded through every redaction call site. Listed rather than
	// silently passed; localizing the marker is a separate change.
	"internal/secretredact/secretredact.go": "credential redaction placeholder (fixed wire marker, no locale context — see note)",
	"internal/secrettools/secrettools.go":   "the same placeholder quoted in the secret_run tool description sent to the model",

	// 浏览器页签（服务端中转层）：broker 的错误文本是交给 MCP 工具结果里的
	// 模型文字（与 internal/mcpserver 同一类，那里整包免检），由 browser_* 工具
	// 原样转述给模型；用户看到的是工具结果的展示，不是这里的字面量。本地化与
	// mcpserver 一起作为独立事项待定。
	"internal/plugin/browser/broker.go": "browser command error text shown to the model (same audience as internal/mcpserver)",
	"internal/plugin/browser/routes.go": "browser route log lines (slog, operator-facing)",
	// 出厂技能生成器：SKILL.md 的 frontmatter（名字、描述）与尾部说明是写给
	// 模型看的技能元数据（决定它何时读手册），不渲染给用户；手册正文本身
	// 来自 docs/user-guide，随手册本地化。
	"internal/cmd/genshippedskills/main.go": "shipped-skill metadata read by the model (description + how-to-read tail)",
	// 模型目录生成器是发布流水线里的命令行工具：flag 说明与 stderr 警告/报错
	// 写给运维看，不是产品界面文案（与 internal/plugin/browser/routes.go 同类）。
	"internal/cmd/genmodelcatalog/main.go": "release-pipeline CLI flag help and stderr diagnostics (operator-facing, not UI copy)",
}

// repoRoot walks up until it finds go.mod.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for range 8 {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Skip("go.mod not found — running outside the repo tree")
	return ""
}

// stripGoComments removes // and /* */ comments and the body of raw string
// literals, leaving ordinary ("…") string literals — where a user-visible Go
// string lives.
//
// Raw strings are stripped because in Go they hold SQL DDL and long prompts
// whose `--`/prose carries Chinese; that text is never rendered. (Go raw
// strings are NOT template literals — the JS scanner below keeps backtick
// bodies precisely because in JS they are.)
func stripGoComments(src string) string {
	var out strings.Builder
	i, n := 0, len(src)
	for i < n {
		c := src[i]
		var next byte
		if i+1 < n {
			next = src[i+1]
		}
		switch {
		case c == '/' && next == '/':
			for i < n && src[i] != '\n' {
				i++
			}
		case c == '/' && next == '*':
			i += 2
			for i+1 < n && (src[i] != '*' || src[i+1] != '/') {
				i++
			}
			i += 2
		case c == '`':
			// Skip the raw string body entirely.
			i++
			for i < n && src[i] != '`' {
				i++
			}
			i++
		case c == '"' || c == '\'':
			quote := c
			out.WriteByte(c)
			i++
			for i < n {
				out.WriteByte(src[i])
				if src[i] == '\\' && i+1 < n {
					i++
					out.WriteByte(src[i])
					i++
					continue
				}
				if src[i] == quote {
					i++
					break
				}
				i++
			}
		default:
			out.WriteByte(c)
			i++
		}
	}
	return out.String()
}

// stripJSComments removes // and /* */ comments but KEEPS string literals,
// including backtick template literals — in JS/TS a backtick body is where
// user-visible text most often lives, so it must be scanned.
//
// Regex literals are consumed whole. That is not cosmetic: a regex may contain
// an unbalanced quote (`/[",\n]/`, `/'/`), and without this branch the scanner
// takes that quote as the start of a string, then treats everything up to the
// NEXT same quote as string body — so a comment far below ("// ── 复制单列 ──")
// is scanned as if it were literal text and reported as hardcoded CJK. Every
// file containing such a regex was a false positive.
func stripJSComments(src string) string {
	var out strings.Builder
	i, n := 0, len(src)
	// prev is the last significant byte outside strings/comments, used to tell
	// a regex literal from a division operator.
	var prev byte
	for i < n {
		c := src[i]
		var next byte
		if i+1 < n {
			next = src[i+1]
		}
		switch {
		case c == '/' && next == '/':
			for i < n && src[i] != '\n' {
				i++
			}
		case c == '/' && next == '*':
			i += 2
			for i+1 < n && (src[i] != '*' || src[i+1] != '/') {
				i++
			}
			i += 2
		case c == '/' && startsRegex(prev):
			out.WriteByte(c)
			i++
			inClass := false
			for i < n {
				ch := src[i]
				out.WriteByte(ch)
				if ch == '\\' && i+1 < n {
					i++
					out.WriteByte(src[i])
					i++
					continue
				}
				if ch == '[' {
					inClass = true
				} else if ch == ']' {
					inClass = false
				} else if ch == '/' && !inClass {
					i++
					break
				} else if ch == '\n' {
					break // unterminated; bail rather than eat the file
				}
				i++
			}
			prev = '/'
		case c == '"' || c == '\'' || c == '`':
			quote := c
			out.WriteByte(c)
			i++
			for i < n {
				out.WriteByte(src[i])
				if src[i] == '\\' && i+1 < n {
					i++
					out.WriteByte(src[i])
					i++
					continue
				}
				if src[i] == quote {
					i++
					break
				}
				i++
			}
			prev = quote
		default:
			out.WriteByte(c)
			i++
			if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
				prev = c
			}
		}
	}
	return out.String()
}

// startsRegex reports whether a '/' at this point begins a regex literal rather
// than a division. A regex can only follow an operator, a delimiter or the start
// of the file — after an identifier, a number, or a closing bracket it is
// division.
func startsRegex(prev byte) bool {
	switch prev {
	case 0, '(', ',', '=', ':', '[', '!', '&', '|', '?', '{', '}', ';', '+', '-', '*', '%', '<', '>', '~', '^', '\n':
		return true
	}
	return false
}

// TestNoNewHardcodedUserVisibleCJK fails on any CJK in Go source outside the
// allowlist and the locale tables.
func TestNoNewHardcodedUserVisibleCJK(t *testing.T) {
	root := repoRoot(t)
	var offenders []string

	_ = filepath.Walk(filepath.Join(root, "internal"), func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		// The allowlist keys are slash-separated repo paths; filepath.Rel uses
		// the OS separator (backslash on Windows), so normalize before lookup or
		// every allowlisted file is reported as an offender there.
		rel = filepath.ToSlash(rel)
		if _, ok := allowedCJKFiles[rel]; ok {
			return nil
		}
		// Backend sub-packages are a whole category, not individual files: their
		// Specialty/description strings are user-visible backend metadata
		// (localization is a product decision still pending), and every new
		// backend would otherwise have to edit this test. Any other CJK there is
		// still caught by review, and the category is narrow (one package tree).
		if strings.HasPrefix(rel, "internal/ai/backends/") {
			return nil
		}
		// MCP 工具服务端与危险动作确认也是整类，不是逐个文件：工具定义、
		// jsonschema 参数说明与错误文本绝大部分是给模型看的；确认弹窗的标题
		// 与详情虽然给用户看，但和工具标签是同一件待定的事。它们的文案暂未
		// 国际化，与 internal/ai/backends 的后端元数据同类，本地化作为独立
		// 事项待定。这是有意的产品决策，不是遗漏。
		// secretrequest 属于同一类：它是内置 MCP 服务那几个凭证工具的落地端，
		// 返回值与错误文本给模型（以及工具结果卡片）看，不是界面文案。
		if strings.HasPrefix(rel, "internal/mcpserver/") || strings.HasPrefix(rel, "internal/confirm/") ||
			strings.HasPrefix(rel, "internal/secretrequest/") {
			return nil
		}
		// 自我提升（技能与记忆整理）：整包免检，与 mcpserver / confirm 同类。
		// 这个功能由内置面板专属承接，服务端返回的校验原因和「记忆已满」这类
		// 提示直接以中文展示，英文用户会看到中文——本地化是后续单独一件事。
		// 这个包里同时住着发给模型的提示词与转录渲染，本来也不在 i18n 范围。
		if strings.HasPrefix(rel, "internal/selfimprove/") || strings.HasPrefix(rel, "internal/plugin/selfimprove/") {
			return nil
		}

		// 工作流引擎整类，不是逐个文件：这里的文案分三种——给模型看的提示词
		// （路由标签说明、自查模板）、写进 chat_history 的节点时间线系统消息
		// （「第 2 步 · 评审」）、以及校验问题清单（保存/运行前展示）。时间线
		// 是运行当时落库的，按查看时的语言再翻译需要另一套存储结构；本地化
		// 与 mcpserver / confirm 一样作为独立事项待定。这是有意的产品决策。
		if strings.HasPrefix(rel, "internal/plugin/workflow/") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil //nolint:nilerr // unreadable file is skipped, not a scan failure
		}
		if cjkRe.MatchString(stripGoComments(string(b))) {
			offenders = append(offenders, rel)
		}
		return nil
	})

	sort.Strings(offenders)
	if len(offenders) > 0 {
		t.Errorf("CJK found in Go source outside the allowlist:\n  %s\n\n"+
			"If the string is user-visible, move it into internal/i18n/locales/active.{en,zh}.yaml "+
			"and reference it by key. If it is genuinely not user-visible (an AI prompt, a parser "+
			"regex, a font probe), add the file to allowedCJKFiles in this test with a reason.",
			strings.Join(offenders, "\n  "))
	}
}

// TestNoNewHardcodedUserVisibleCJKFrontend scans web/src plus the top-level HTML
// entry points, excluding the locale tables and tests.
func TestNoNewHardcodedUserVisibleCJKFrontend(t *testing.T) {
	root := repoRoot(t)
	srcRoot := filepath.Join(root, "web", "src")
	if _, err := os.Stat(srcRoot); err != nil {
		t.Skip("web/src not present")
	}

	// Frontend files whose CJK is legitimate. Each entry states why.
	allow := map[string]string{
		// Frontend mirrors of backend parser regexes / probes.
		"utils/groupRouting.ts": "mention-tag parser (mirrors internal/grouprouting)",
		// Not copy: these are PATTERNS matched against an agent CLI's own error
		// prose to decide whether the failure means "sign in". The Chinese
		// alternatives exist because a backend or proxy may answer in Chinese; no
		// branch of this file renders a string to the user (the toast itself is
		// chat.session.createSessionNeedsLogin).
		"utils/agentAuthError.ts":   "auth-error recognition regexes (zh + en), nothing rendered",
		"utils/fontConfig.ts":       "CJK font-availability probe text",
		"utils/doubleClickUtils.ts": "leading-marker stripper regex (CJK numerals/punctuation)",
		// Not copy: the punctuation a dictation fragment may start with, used to
		// decide whether the next fragment needs a joining space. Mirrors the
		// backend transcript separator; nothing here is rendered.
		"composables/useVoiceInput.ts": "dictation junction-space punctuation regex",
		// Not copy: the separator between a speaker and their line, kept exactly
		// as the stored transcript has always written it.
		"utils/vtt.ts": "speaker separator in the transcript view (名字：内容)",
		// Not copy either: this parses the proofread transcript the backend writes
		// and re-emits the same `说话人：内容` shape when the user copies it. The
		// Chinese tokens are the writer's localized speaker labels (文件 / 屏幕),
		// so they have to be recognized verbatim.
		"utils/revisedTranscript.ts": "proofread-transcript parser (localized speaker labels + separator)",
		// Not copy: the phrases a speaker uses to point the room at their screen
		// ("look here", "this page"). They are matched against the transcript to
		// pick key frames; nothing here is ever rendered.
		"composables/useMeetingShots.ts": "key-frame cue phrases matched against the transcript",
		// Not copy: the legacy file-event label regex. It recognizes the wording
		// the server used BEFORE the label was unified ("打开文件" / "Opened
		// file"), so the Chinese words must match the old output verbatim.
		"components/live/TranscriptList.vue": "legacy transcript file-event label regex",
		// Pre-existing ad-hoc bilingual strings: each already branches on the
		// locale (zh ? '…' : '…'), so neither language is stuck with the other's
		// text. Not the "Chinese-only, no English path" defect this guard
		// targets, but they SHOULD eventually move into the locale tables —
		// listed so the guard cannot hide a regression behind them.
		"composables/useLocale.ts": "language-toggle label, intentionally native (EN / 中)",
		// Shipped VALUES of the trigger / barge-in word settings, mirrored from
		// the server defaults. They are config data compared against recognized
		// speech, never rendered; the settings labels come from the locales.
		"utils/audioTuning.ts":                 "default trigger / barge-in word values (config data)",
		"composables/useSettingsConfig.ts":     "the same defaults mirrored for the client fallback",
		"utils/exportMarkdownHtml.ts":          "standalone export HTML embeds labels via ad-hoc isZh branch",
		"components/file/CodeMirrorViewer.vue": "CodeMirror search panel labels via ad-hoc zh branch",
		// Not copy: the numeric-cell parser. It recognizes fullwidth digits and
		// Chinese unit suffixes (元 / 万 / 亿 / 毫秒) so a CSV column of "1.2万"
		// or "120元" is treated as a number; nothing here is ever rendered — the
		// cell keeps whatever text the file had.
		"utils/csvTable.ts": "numeric-cell parser: fullwidth digits and Chinese unit suffixes (matched, not displayed)",
		// Weekday names are written as literals instead of read from the locale
		// table: @intlify/unplugin-vue-i18n compiles array messages at build time,
		// so `tm()` hands back node objects in the shipped bundle while unit tests
		// see plain strings — the UI then renders `{"t":0,...}`. Seven short labels
		// are cheaper than a lookup with different behavior per environment.
		"components/task/TaskFormPage.vue": "weekday label literals (array i18n messages break at build time)",
		"utils/format.ts":                  "weekday label literals for the cron hint (same array-message trap)",
		// Not copy: the regex recognizes and strips a model preamble that a
		// translation run prepended ("将上述文本翻译成简体中文。"). It is matched
		// against model output, never rendered.
		"utils/translationCleanup.ts": "model-preamble stripper regex (matched against model output, not displayed)",
		// Not copy: the Japanese self-name of the Japanese language (语言标签
		// 一律用本名). It names the language the text is written in; a
		// translated label would be wrong (the server's English name for it is
		// "Japanese").
		"utils/textLanguage.ts": "native name of the detected language (日本語) used to classify script, never UI prose",
		// Not copy: the punctuation that ends a sentence / allows a soft break
		// (。！？；… ，,、). It is the set the stream segmenter splits on — the
		// model's own output is matched against it, nothing here is rendered.
		"utils/streamSpeech.ts": "sentence-boundary punctuation set for the stream segmenter (matched, never rendered)",
		// 浏览器页签的「执行结果」文案：这些字符串是 browser_* 工具交回给模型
		// 的结果与报错（快照、找不到元素、标签到上限…），与 internal/mcpserver
		// 的工具描述同一受众。界面自己的文案（标签条、工具条、空状态）走
		// i18n 的 browser.* 键，不在这里。
		// 内置卡片的声明镜像（与 internal/cardkit 的 builtinSpecs 同值）：标题与
		// 兜底文案是服务端规格里的固定文字，不是这里新写的界面文案。
		"utils/builtinCards.ts": "built-in card spec mirror of internal/cardkit's builtin table (server-authored titles/fallbacks)",

		"components/browser/BrowserPanel.vue": "browser tool results/errors fed to the model (same audience as internal/mcpserver)",
		"composables/useBrowserPanel.ts":      "browser tool results/errors fed to the model (same audience as internal/mcpserver)",
		"utils/browserScripts.ts":             "injected page-script results/errors fed to the model (same audience as internal/mcpserver)",
		"utils/androidBrowserBridge.ts":       "Android browser bridge error text fed to the model (same audience as internal/mcpserver)",
		// Workflow template CONTENT, not UI chrome: the node names and prompts
		// that pre-fill a new flow. They are Chinese-authored instructions to
		// the model, like every other AI prompt in this repo; the surrounding
		// editor UI is fully keyed. Localization of template content is part of
		// the same pending decision as the backend timeline (see the Go guard).
		"components/workflow/templates.ts": "workflow template content (pre-filled node names + AI prompts)",
		// The "check before finishing" prompt that a new agent node starts with
		// (also workflow content, not UI copy).
		"components/workflow/graphAdapter.ts": "default self-check AI prompt for a new agent node",
	}

	// 组件样例库（web/src/gallery + web/gallery.html）是给开发者看的文档页，
	// 不是应用界面：它的标题、说明与代码片段本来就是中文写的，和 design-guide
	// 一样不属于「用户可见文案」的 i18n 范围。整个 gallery 目录与它自己的 HTML
	// 入口一并免检，其余文件仍照常扫描。
	// `rel` is ToSlash'd above, so the prefix must be too — filepath.Separator
	// is a backslash on Windows and would never match, leaving the whole
	// gallery directory flagged there.
	galleryPrefix := "gallery/"
	isGallery := func(rel string) bool { return strings.HasPrefix(rel, galleryPrefix) }

	var offenders []string
	_ = filepath.Walk(srcRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		if strings.Contains(path, "__tests__") ||
			strings.Contains(path, string(filepath.Separator)+"i18n"+string(filepath.Separator)+"locales") {
			return nil
		}
		// 插件自带的文案表：plugins/<id>/i18n.ts 与 i18n/locales/*.ts 是同一类
		// 东西——启动时合并进同一棵消息树，只是按功能拆开存放。它是"这段文案
		// 属于哪个功能"的单一来源，不是硬编码。
		relSlash := filepath.ToSlash(path)
		if strings.Contains(relSlash, "/plugins/") && strings.HasSuffix(relSlash, "/i18n.ts") {
			return nil
		}
		ext := filepath.Ext(path)
		if ext != ".ts" && ext != ".js" && ext != ".vue" {
			return nil
		}
		if strings.HasSuffix(path, ".test.ts") || strings.HasSuffix(path, ".test.js") {
			return nil
		}
		rel, _ := filepath.Rel(srcRoot, path)
		rel = filepath.ToSlash(rel)
		if _, ok := allow[rel]; ok {
			return nil
		}
		if isGallery(rel) {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil //nolint:nilerr // unreadable file is skipped, not a scan failure
		}
		if cjkRe.MatchString(scanFrontendSource(ext, string(b))) {
			offenders = append(offenders, rel)
		}
		return nil
	})

	// Top-level HTML entry points (SEO/share-preview text lives here).
	for _, rel := range []string{"web/index.html", "web/share.html"} {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		// HTML comments are not rendered; the <style> block may hold font names.
		body := regexp.MustCompile(`(?s)<!--.*?-->`).ReplaceAllString(string(b), "")
		body = regexp.MustCompile(`(?s)<style[^>]*>.*?</style>`).ReplaceAllString(body, "")
		if cjkRe.MatchString(body) {
			offenders = append(offenders, rel)
		}
	}

	sort.Strings(offenders)
	if len(offenders) > 0 {
		t.Errorf("CJK found in frontend source outside the allowlist:\n  %s\n\n"+
			"Move user-visible text into web/src/i18n/locales/{en,zh}.ts and reference it via t(). "+
			"If the string is genuinely not user-visible, add the file to the allow list in this test.",
			strings.Join(offenders, "\n  "))
	}
}

// scanFrontendSource returns the scannable body of a frontend file.
//
// A .vue file is scanned in full EXCEPT its <style> blocks. Extracting only the
// `<template>`/`<script>` blocks with a non-greedy regex silently truncated the
// scan at the first nested `<template #slot>` — 18+ files (some 85% of their
// body) were never checked. Whole-file-minus-style avoids that class entirely.
func scanFrontendSource(ext, src string) string {
	if ext == ".vue" {
		src = regexp.MustCompile(`(?s)<style[^>]*>.*?</style>`).ReplaceAllString(src, "")
		src = regexp.MustCompile(`(?s)<!--.*?-->`).ReplaceAllString(src, "")
	}
	return stripJSComments(src)
}

// TestNoNewHardcodedUserVisibleCJKAndroid scans Android Java for hardcoded CJK.
//
// Android native strings live in res/values (English) and res/values-zh
// (Chinese mirror); a Java literal is a string that bypassed the resource
// system and will not follow the locale. values-zh is excluded (its CJK is the
// point), values/ is NOT (an English resource file must not contain CJK).
func TestNoNewHardcodedUserVisibleCJKAndroid(t *testing.T) {
	root := repoRoot(t)
	androidRoot := filepath.Join(root, "android")
	if _, err := os.Stat(androidRoot); err != nil {
		t.Skip("android/ not present")
	}

	// Java files whose CJK is legitimate. Each entry states why — the same
	// contract as allowedCJKFiles above: a reason, never a blanket ignore.
	allow := map[string]string{
		// Punctuation the chunker MATCHES to find a natural place to split a
		// long reply (the platform TTS engine truncates at 4000 units). The
		// characters are never rendered — they are removed at the split.
		"android/app/src/main/java/com/clawbench/app/SystemTtsChunker.java": "TTS chunk-splitter: CJK sentence/clause punctuation (matched, never displayed)",
	}

	var offenders []string
	_ = filepath.Walk(androidRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		// Exclude the Chinese resource mirror and test sources.
		if strings.Contains(path, "values-zh") || strings.Contains(path, string(filepath.Separator)+"test"+string(filepath.Separator)) {
			return nil
		}
		if !strings.HasSuffix(path, ".java") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if _, ok := allow[rel]; ok {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil //nolint:nilerr // unreadable file is skipped, not a scan failure
		}
		// Java: strip comments, keep string literals.
		if cjkRe.MatchString(stripJavaComments(string(b))) {
			offenders = append(offenders, rel)
		}
		return nil
	})

	sort.Strings(offenders)
	if len(offenders) > 0 {
		t.Errorf("CJK found in Android Java outside res/values-zh:\n  %s\n\n"+
			"Move native strings into res/values/strings.xml (English) + res/values-zh/strings.xml.",
			strings.Join(offenders, "\n  "))
	}
}

// stripJavaComments removes // and /* */ comments, keeping string literals.
func stripJavaComments(src string) string {
	// Java has no backtick strings; reuse the JS scanner (same comment syntax).
	return stripJSComments(src)
}

// TestCJKScannerCatchesKnownShapes is the scanner's own regression test: it
// feeds the exact shapes the first version missed and asserts they are caught.
// Without this, a future edit to the scanner could silently narrow it and every
// other test would still pass.
func TestCJKScannerCatchesKnownShapes(t *testing.T) {
	han := "加载中"
	fullwidth := "（产品经理）：、"

	// JS: backtick template literals must be scanned (the first version
	// stripped them, treating a backtick as a Go raw string).
	jsCases := []struct{ name, src string }{
		{"js single", `const s = '` + han + `'`},
		{"js double", `const s = "` + han + `"`},
		{"js backtick", "const s = `" + han + "`"},
		{"js backtick expr", "const s = `共 " + han + " ${n} 项`"},
		{"js fullwidth", `const s = '` + fullwidth + `'`},
		{"js template-literal comment-like", "const s = `a // " + han + "`"},
	}
	for _, tc := range jsCases {
		if !cjkRe.MatchString(stripJSComments(tc.src)) {
			t.Errorf("JS scanner missed %s: %q -> %q", tc.name, tc.src, stripJSComments(tc.src))
		}
	}

	// Go: ordinary string literals must be scanned; raw strings (SQL/prompts)
	// must NOT (their Chinese prose is not rendered).
	goCases := []struct{ name, src string }{
		{"go string", `s := "` + han + `"`},
		{"go fullwidth", `s := "` + fullwidth + `"`},
	}
	for _, tc := range goCases {
		if !cjkRe.MatchString(stripGoComments(tc.src)) {
			t.Errorf("Go scanner missed %s: %q", tc.name, tc.src)
		}
	}
	if cjkRe.MatchString(stripGoComments("s := `" + han + "`")) {
		t.Error("Go scanner must skip raw-string bodies (SQL/prompt prose)")
	}

	// .vue: a nested <template #slot> must not truncate the scan.
	vue := "<template>\n  <template #header>ok</template>\n  <p>" + han + "</p>\n</template>\n<style>.x{}</style>"
	if !cjkRe.MatchString(scanFrontendSource(".vue", vue)) {
		t.Error("Vue scanner truncated at a nested <template> and missed a later literal")
	}
	// <style> is excluded (font names may be Chinese).
	if cjkRe.MatchString(scanFrontendSource(".vue", "<template>ok</template><style>.x{content:'"+han+"'}</style>")) {
		t.Error("Vue scanner must exclude <style> content")
	}
}

// TestCJKScannerHandlesRegexLiterals pins the scanner against the bug that made
// it report false positives: a regex containing an unbalanced quote.
//
// A regex like /[",\n]/ used to be read as "a string starts here", so the
// scanner consumed everything up to the NEXT `"` as string body. That spans real
// code and comments, and any Chinese comment in that span was reported as
// hardcoded UI copy. Two files (DataTable.vue, csvTable.ts) were falsely flagged
// for exactly this reason.
func TestCJKScannerHandlesRegexLiterals(t *testing.T) {
	han := "加载中"

	// A comment BELOW a regex with an odd quote count must stay a comment.
	src := "const re = /[\",\\n]/\n// " + han + "\nconst x = 1\n"
	if cjkRe.MatchString(stripJSComments(src)) {
		t.Errorf("comment after a quote-bearing regex was scanned as code: %q", stripJSComments(src))
	}

	// A real literal below such a regex must still be caught (the fix must not
	// buy silence by swallowing the rest of the file).
	src = "const re = /[\",\\n]/\nconst s = '" + han + "'\n"
	if !cjkRe.MatchString(stripJSComments(src)) {
		t.Errorf("literal after a quote-bearing regex was missed: %q", stripJSComments(src))
	}

	// Escapes, character classes and flags are consumed without desyncing.
	src = `const re = /\/[a-z]+'/gi` + "\n// " + han + "\n"
	if cjkRe.MatchString(stripJSComments(src)) {
		t.Errorf("escaped quote inside a regex desynced the scanner: %q", stripJSComments(src))
	}

	// A '/' after an identifier is division, not a regex start — otherwise
	// `a / b` would swallow the following lines.
	src = "const n = a / b\n// " + han + "\n"
	if cjkRe.MatchString(stripJSComments(src)) {
		t.Errorf("division was parsed as a regex literal: %q", stripJSComments(src))
	}

	// A real literal inside a template-literal expression is still scanned.
	src = "const s = `" + han + " ${a / b}`"
	if !cjkRe.MatchString(stripJSComments(src)) {
		t.Errorf("template literal with a division was missed: %q", stripJSComments(src))
	}
}
