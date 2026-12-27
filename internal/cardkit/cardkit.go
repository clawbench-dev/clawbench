// Package cardkit is the single implementation of "a block the model writes
// becomes a card in the chat".
//
// A card is declared by data, not by code: an app manifest carries a Spec
// (tag name, attributes, fallback text, prompt fragment). This package turns
// those specs into a registry, finds the card blocks in assistant text, and
// validates their payloads. It deliberately knows nothing about HTTP, storage
// or Vue, so every layer can depend on it without an import cycle.
//
// # The card block
//
// A card is one fenced code block whose language is FenceLanguage, holding
// exactly one JSON object:
//
//	```cb-card
//	{"card":"todo","data":{"id":3}}
//	```
//
// `card` names a declared tag, `data` carries the payload (optional, default
// {}). The fence reading rules are copied from deepseek-harness's action-card
// scanner; see internal/blockfence.
//
// # Failure is visible, never silent
//
// A block that cannot be validated is NOT stripped and does NOT become a card.
// The caller keeps the raw span in the text so the content survives; the
// alternative (dropping it) has already cost this project a question that
// disappeared from a conversation.
package cardkit

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"clawbench/internal/blockfence"
)

// FenceLanguage is the info-string word that marks a card block. The fence
// scanner itself lives in internal/blockfence (shared with the engine-internal
// schedule signals, which use their own cb-schedule fence); this alias keeps
// the package's historical name.
const FenceLanguage = blockfence.CardLanguage

// AttrType is the value type of one declared attribute.
type AttrType string

const (
	// AttrString is any non-empty string.
	AttrString AttrType = "string"
	// AttrNumber is a JSON integer (no fraction, no string). It carries no
	// implicit sign rule: an id and a count are both just integers, and the
	// range each one allows is declared with Min/Max when it matters (an id
	// writes min: 1, a count writes min: 0). A bare number with no bounds takes
	// any integer.
	AttrNumber AttrType = "number"
	// AttrJSON is a structured JSON value (an object or an array). The generic
	// rule only checks that it is present and valid JSON; the card's own
	// built-in validator (Spec.payloadValidate) checks its inner shape. Used by
	// the platform's answerable cards (ask questions, confirm options).
	AttrJSON AttrType = "json"
)

// Attr declares one attribute a card tag must/may carry.
type Attr struct {
	Name     string   `json:"name"`
	Required bool     `json:"required,omitempty"`
	Type     AttrType `json:"type,omitempty"`
	// Min / Max bound a number attribute's value (inclusive). Optional: unset
	// means unbounded on that side. Only valid on Type == AttrNumber.
	Min *int `json:"min,omitempty"`
	Max *int `json:"max,omitempty"`
}

// Spec is one card type, derived from an app manifest.
type Spec struct {
	// Tag is the card name the model writes in a card block, e.g. "scheduled-task".
	Tag string `json:"tag"`
	// App is the app id whose page renders this card.
	App string `json:"app"`
	// Title is the card's display name when the payload carries no title.
	Title string `json:"title,omitempty"`
	// Fallback is a plain-text template used when the app cannot render.
	// Attribute values are substituted for {{name}}.
	Fallback string `json:"fallback,omitempty"`
	// Attributes is the declared payload shape.
	Attributes []Attr `json:"attributes,omitempty"`
	// Entry is the module path relative to the app directory, default "card.js".
	Entry string `json:"entry,omitempty"`
	// Presentation is how the card appears in the message stream: "inline"
	// (title bar + body, the default for cards) or "expand" (a capsule that
	// opens the body in the drawer). The manifest normalizes the empty value
	// to "inline" before a Spec reaches the registry.
	Presentation string `json:"presentation,omitempty"`
	// DataSource names the server-side reader for id-only cards.
	DataSource string `json:"dataSource,omitempty"`
	// ReadPath is the hosted app's own read endpoint, with {{id}} as the
	// placeholder. The card host fetches it through the app proxy.
	ReadPath string `json:"readPath,omitempty"`
	// Kind is "hosted" or "frontend"; the card host uses it to choose between
	// the app proxy (request) and the platform invoke path.
	Kind string `json:"kind,omitempty"`
	// Icon is the card header icon name; unknown values fall back to the
	// generic card icon.
	Icon string `json:"icon,omitempty"`
	// Capabilities lists what the declaring app declared in its manifest. The
	// card bridge uses it to reject a capability the app never asked for, with
	// the same wording the backend uses; it is informational, not a second
	// source of truth (the platform still checks the manifest on every call).
	Capabilities []string `json:"capabilities,omitempty"`
	// IDField names the details field that carries the record id, default "id".
	IDField string `json:"idField,omitempty"`
	// Version changes when the module file changes, so the browser can bust its
	// module cache instead of running yesterday's code.
	Version string `json:"version,omitempty"`
	// Authored says who may produce this card: AuthoredModel (the default) is
	// a card the model writes as a cb-card fence; AuthoredPlatform is a card
	// only the platform may plant, and a fence naming it is refused
	// (ReasonPlatformOnly) so a model cannot ask itself a question.
	Authored string `json:"authored,omitempty"`
	// Answerable marks a card that asks the user for an answer: its block stays
	// open until it is settled, expired or cancelled. It is also what gates the
	// generic answer endpoint (POST /api/cards/answer): a card whose answer
	// takes another road must leave this false. The credential card is the one
	// such case — see TagSecret.
	Answerable bool `json:"answerable,omitempty"`
	// Channel is where an answer to the card goes: record (write the
	// settlement only), message (turn the answer into a user message),
	// waiter (wake the pending request that is blocked on it) or handoff
	// (tell the workflow engine this step is handed over to the next one).
	// Required when Answerable is true.
	Channel string `json:"channel,omitempty"`

	// Prompt is the instruction fragment injected into the agent prompt.
	// It is server-side only and never sent to the browser.
	Prompt string `json:"-"`
	// PromptScope says where Prompt is injected: "always", or
	// "command:<name>" for an on-demand command such as /cb-task.
	PromptScope string `json:"-"`

	// payloadValidate is a built-in tag's strict payload checker: for a card
	// whose data is a nested JSON structure an attribute list cannot express
	// (the ask questions / confirm options). Nil for ordinary declaration-driven
	// cards, which go through validateData.
	payloadValidate func(data map[string]json.RawMessage) (map[string]any, string)
	// payloadExample is the built-in card's canonical example JSON object, used
	// by FormatExample instead of synthesizing one from the attribute list.
	payloadExample string
}

// Values of Spec.Authored.
const (
	// AuthoredModel (the default) lets the model write this card as a cb-card
	// fence.
	AuthoredModel = "model"
	// AuthoredPlatform marks a card only the platform may plant.
	AuthoredPlatform = "platform"
)

// Values of Spec.Channel.
const (
	// ChannelRecord writes the settlement and nothing else; the model sees a
	// receipt on its next turn.
	ChannelRecord = "record"
	// ChannelMessage also sends the answer as a user message.
	ChannelMessage = "message"
	// ChannelWaiter wakes the pending request that is blocked on the answer.
	ChannelWaiter = "waiter"
	// ChannelHandoff tells the workflow engine that this step is handed over to
	// the next one: the answer does not become a user message and wakes no
	// waiter — it settles the node and lets the engine follow the card's routes.
	ChannelHandoff = "handoff"
)

// TagSecret is the tag of the credential-request card: the platform plants it
// when the model asks for a missing credential, and it is answered by
// POST /api/secrets/request/respond (the value goes straight into the vault).
// No other road may settle it, which is why the swap from "is the card
// answerable" to "may this endpoint settle it" is spelled out here once.
const TagSecret = "secret"

// presentationInline is the presentation value of a card drawn inline in the
// message stream (as opposed to expand / dialog).
const presentationInline = "inline"

// TagHandoff is the tag of the handoff card: the model writes it at the end of
// a workflow node's reply to hand the step over to the next one. Its payload
// carries the handoff content (what the next step receives) and the conditional
// edges this step matched (routes, may be several).
const TagHandoff = "handoff"

var (
	mu    sync.RWMutex
	specs = map[string]Spec{}
)

// BuiltinApp is the App value of the platform's own cards. They belong to no
// installed app: the spec is written here, not in a manifest, and the frontend
// draws them from its own built-in module.
const BuiltinApp = "builtin"

// builtinSpecs are the cards the platform itself declares.
//
// They live in a table of their own on purpose: Set replaces the app table
// with whatever apps are installed right now (apphost passes nil when the apps
// directory does not exist, and ResetForTest clears it between tests), and a
// refresh of the apps must never be able to drop a card the platform owns. The
// app table wins on a tag collision, because canDeclare decides who may claim
// a platform card tag and that rule lives outside this package.
var builtinSpecs = buildBuiltinSpecs()

// buildBuiltinSpecs assembles the platform card declarations. The prompt of
// each one is generated from its own spec through FormatExample, so the shape
// it teaches can never drift from the shape Extract reads.
//
// A built-in spec passes the same Validate() every app declaration passes:
// App carries the BuiltinApp sentinel instead of an app id. Keeping one rule
// set for both is worth more than a second code path for two fields that only
// matter for provenance, and a test pins that these specs validate.
func buildBuiltinSpecs() map[string]Spec {
	scheduledTask := Spec{
		Tag:      "scheduled-task",
		App:      BuiltinApp,
		Title:    "定时任务",
		Fallback: "已创建定时任务 #{{id}}",
		Attributes: []Attr{
			{Name: "id", Required: true, Type: AttrNumber, Min: intPtr(1)},
		},
		// The task reader in handler/apps_renderers.go answers card.read for this
		// tag; the card only carries the id and the platform fetches details.
		DataSource:  "task",
		Icon:        "clock",
		PromptScope: "command:cb-task",
		// The task card is inline in the message stream, as it has always been.
		Presentation: presentationInline,
	}
	scheduledTask.Prompt = "输出定时任务卡片块（把 id 换成实际的任务 id）：\n" + FormatExample(scheduledTask)

	// The model's question card: the whole "ask the user" interaction is a card
	// the model writes, no longer a fake tool call. Its payload is checked by
	// its own strict validator because the shape (questions[]) is nested JSON
	// that the attribute table cannot express.
	askCard := Spec{
		Tag:          "ask",
		App:          BuiltinApp,
		Title:        "提问",
		Fallback:     "等待你的回答",
		Icon:         "ask",
		Presentation: presentationInline,
		Authored:     AuthoredModel,
		Answerable:   true,
		Channel:      ChannelMessage,
		PromptScope:  "always",
	}
	askCard.payloadValidate = validateAskPayload
	askCard.payloadExample = `{"card":"ask","data":{"questions":[{"id":"q1","header":"方案选择","question":"你更倾向哪种实现方式？","multiSelect":false,"options":[{"label":"方案 A","description":"快但不够安全"},{"label":"方案 B","description":"安全但慢"}]}]}}`
	askCard.Prompt = "要给用户选项或确认时，在回答里写一张 ask 卡片块（questions 里每题给 id、question 与 label/description 的 options）：\n" + FormatExample(askCard)

	// The platform's confirmation card (a blocking tool call, an ACP permission
	// request): only the platform can plant it — a model writing a confirm fence
	// is refused, otherwise it could ask itself "may I proceed?" and proceed.
	confirmCard := Spec{
		Tag:          "confirm",
		App:          BuiltinApp,
		Title:        "需确认",
		Fallback:     "需要你确认",
		Icon:         "confirm",
		Presentation: "dialog",
		Authored:     AuthoredPlatform,
		Answerable:   true,
		Channel:      ChannelWaiter,
	}
	confirmCard.payloadValidate = validateConfirmPayload
	confirmCard.payloadExample = `{"card":"confirm","data":{"title":"删除任务","detail":"任务「每日备份」每天 18:00","options":[{"id":"allow","label":"允许","kind":"allow_once"},{"id":"deny","label":"拒绝","kind":"reject_once"}]}}`

	// The workflow handoff card: the model writes it at the end of a step's
	// reply. It is both a visible inline card (handoff content + the routes it
	// matched) and the engine signal that this step is done: its answer goes to
	// the workflow engine (ChannelHandoff), never to the model as a user message.
	handoffCard := Spec{
		Tag:          TagHandoff,
		App:          BuiltinApp,
		Title:        "交接",
		Fallback:     "已交接给下一步",
		Icon:         "handoff",
		Presentation: presentationInline,
		Authored:     AuthoredModel,
		Answerable:   true,
		Channel:      ChannelHandoff,
		PromptScope:  "command:workflow-handoff",
	}
	handoffCard.payloadValidate = validateHandoffPayload
	handoffCard.payloadExample = `{"card":"handoff","data":{"handoff":"给下一步的交接内容（Markdown）","routes":["e1"]}}`
	handoffCard.Prompt = "完成这一步后，在回复末尾写一张 handoff 交接卡（handoff 是交给下一步的内容，routes 是命中的出边 id，可多个）；下一步只能看到 handoff 里的内容、看不到你的回复正文，要交给它的东西必须完整写进 handoff，正文尽量简短：\n" + FormatExample(handoffCard)

	// The credential card: secretrequest plants it (dialog, as a masked input)
	// when the model asks for a key nobody has saved yet. Platform-only for the
	// same reason as the confirm card — a model must not be able to fake "the
	// platform needs your password here".
	//
	// It is deliberately NOT Answerable. An answer batch through
	// POST /api/cards/answer would settle the card with a token ("saved")
	// while no value ever reached the vault: the user would be told the
	// credential is stored when nothing is. The value has exactly one road —
	// POST /api/secrets/request/respond -> secretstore.Create — so the card
	// stays out of the answerable set and ServeCardAnswer turns it away by
	// name. Because Answerable is false, the Channel/Answerable interlock in
	// validate() also forbids declaring a channel here: the card instance's
	// channel ("waiter", set by the broker in cardreq) belongs to the pending
	// request, not to a declaration that takes no answer.
	secretCard := Spec{
		Tag:          TagSecret,
		App:          BuiltinApp,
		Title:        "需要填写凭证",
		Fallback:     "需要你填写凭证",
		Icon:         "key",
		Presentation: "dialog",
		Authored:     AuthoredPlatform,
	}
	secretCard.payloadValidate = validateSecretPayload
	secretCard.payloadExample = `{"card":"secret","data":{"name":"OPENAI_API_KEY","description":"调用模型用的 OpenAI 凭证","reason":"下一步要调用 OpenAI 接口"}}`

	return map[string]Spec{
		scheduledTask.Tag: scheduledTask,
		askCard.Tag:       askCard,
		confirmCard.Tag:   confirmCard,
		handoffCard.Tag:   handoffCard,
		secretCard.Tag:    secretCard,
	}
}

// tagPattern is deliberately narrow: a tag name ends up in prompt text, in a
// regex and in a URL query. Lowercase letters, digits and hyphens are all it
// needs.
var tagPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

var attrNamePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]*$`)

// Set replaces the registry of app-declared cards with list. The built-in
// cards are not part of that table and are untouched: Set(nil) forgets every
// installed app's cards, not the platform's own.
//
// Duplicate tags are an error: two apps claiming the same tag would make the
// rendered card depend on scan order, which is exactly the kind of silent
// disagreement this package exists to prevent.
func Set(list []Spec) error {
	next := make(map[string]Spec, len(list))
	for _, s := range list {
		if err := Validate(s); err != nil {
			return err
		}
		if _, ok := next[s.Tag]; ok {
			return fmt.Errorf("card tag %q is declared twice", s.Tag)
		}
		next[s.Tag] = s
	}
	mu.Lock()
	specs = next
	mu.Unlock()
	return nil
}

// Validate reports whether s is usable. Exported so the app manifest can use
// the same rules as the registry instead of keeping a second copy.
func Validate(s Spec) error { return s.validate() }

// EntryFile returns the module path, defaulting to card.js.
func (s Spec) EntryFile() string {
	if s.Entry == "" {
		return "card.js"
	}
	return s.Entry
}

func validScope(scope string) bool {
	if scope == "always" {
		return true
	}
	name, ok := strings.CutPrefix(scope, "command:")
	return ok && tagPattern.MatchString(name)
}

// ResetForTest clears the app-declared registry. Production never calls it:
// the registry is assembled once at startup from the installed apps. The
// built-in cards stay, because they belong to the platform rather than to any
// test fixture.
func ResetForTest() {
	mu.Lock()
	specs = map[string]Spec{}
	mu.Unlock()
}

// Get returns the spec for a tag: an app's declaration first, then the
// platform's own.
func Get(tag string) (Spec, bool) {
	mu.RLock()
	s, ok := specs[tag]
	mu.RUnlock()
	if ok {
		return s, true
	}
	s, ok = builtinSpecs[tag]
	return s, ok
}

// All returns every spec — installed apps' first, then the built-in ones that
// no app overrode — sorted by tag so the list endpoint and the prompt are
// stable across runs.
func All() []Spec {
	mu.RLock()
	out := make([]Spec, 0, len(specs)+len(builtinSpecs))
	seen := make(map[string]bool, len(specs))
	for _, s := range specs {
		out = append(out, s)
		seen[s.Tag] = true
	}
	mu.RUnlock()
	for _, s := range builtinSpecs {
		if !seen[s.Tag] {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tag < out[j].Tag })
	return out
}

// BuiltinAll returns the platform's own card specs, sorted by tag, regardless
// of which apps are installed.
//
// All() is not enough for the declaration rule: an app declaring the same tag
// shadows the built-in spec there, and the built-in declarations must never
// disappear just because someone claimed the tag.
func BuiltinAll() []Spec {
	out := make([]Spec, 0, len(builtinSpecs))
	for _, s := range builtinSpecs {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tag < out[j].Tag })
	return out
}

// PromptsFor returns the prompt fragments whose scope matches scope, one per
// line. An empty result means no installed card is active in that scope.
func PromptsFor(scope string) string {
	var lines []string
	for _, s := range All() {
		if s.Prompt != "" && s.PromptScope == scope {
			lines = append(lines, strings.TrimSpace(s.Prompt))
		}
	}
	return strings.Join(lines, "\n")
}

func (s Spec) validate() error { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	if !tagPattern.MatchString(s.Tag) {
		return fmt.Errorf("card tag %q is invalid: use lowercase letters, digits and hyphens", s.Tag)
	}
	if err := s.validateRequired(); err != nil {
		return err
	}
	seen, err := s.validateAttributes()
	if err != nil {
		return err
	}
	if s.IDField != "" && !seen[s.IDField] {
		return fmt.Errorf("card %q: idField %q must be one of its attributes", s.Tag, s.IDField)
	}
	if err := s.validateReadPath(); err != nil {
		return err
	}
	if s.Kind != "" && s.Kind != "hosted" && s.Kind != "frontend" {
		return fmt.Errorf("card %q: kind %q is invalid", s.Tag, s.Kind)
	}
	switch s.Presentation {
	case "", presentationInline, "expand", "dialog":
	default:
		return fmt.Errorf("card %q: presentation %q is invalid (use \"inline\", \"expand\" or \"dialog\")", s.Tag, s.Presentation)
	}
	switch s.Authored {
	case "", AuthoredModel, AuthoredPlatform:
	default:
		return fmt.Errorf("card %q: authored %q is invalid (use \"model\" or \"platform\")", s.Tag, s.Authored)
	}
	switch s.Channel {
	case "", ChannelRecord, ChannelMessage, ChannelWaiter, ChannelHandoff:
	default:
		return fmt.Errorf("card %q: channel %q is invalid (use \"record\", \"message\", \"waiter\" or \"handoff\")", s.Tag, s.Channel)
	}
	if s.Answerable && s.Channel == "" {
		return fmt.Errorf("card %q: an answerable card must declare a channel", s.Tag)
	}
	if !s.Answerable && s.Channel != "" {
		return fmt.Errorf("card %q: channel %q requires answerable", s.Tag, s.Channel)
	}
	return nil
}

// validateRequired checks the fields every card must carry (or carry one of),
// in the order a spec author reads them.
func (s Spec) validateRequired() error {
	if strings.TrimSpace(s.App) == "" {
		return fmt.Errorf("card %q: app is required", s.Tag)
	}
	// A platform-authored card needs no prompt: the model must never be taught
	// to write it (a fence naming it is refused).
	if s.effectiveAuthored() != AuthoredPlatform {
		if strings.TrimSpace(s.Prompt) == "" {
			return fmt.Errorf("card %q: prompt is required", s.Tag)
		}
		if !validScope(s.PromptScope) {
			return fmt.Errorf("card %q: promptScope %q is invalid (use \"always\" or \"command:<name>\")", s.Tag, s.PromptScope)
		}
	} else if s.Prompt != "" && !validScope(s.PromptScope) {
		return fmt.Errorf("card %q: promptScope %q is invalid (use \"always\" or \"command:<name>\")", s.Tag, s.PromptScope)
	}
	if strings.TrimSpace(s.Title) == "" && strings.TrimSpace(s.Fallback) == "" {
		return fmt.Errorf("card %q: title or fallback is required so a failed render stays readable", s.Tag)
	}
	if entry := s.EntryFile(); entry != "card.js" && !strings.HasSuffix(entry, ".js") {
		return fmt.Errorf("card %q: entry %q must be a .js module", s.Tag, entry)
	}
	return nil
}

// effectiveAuthored returns the authored value with the empty default applied.
func (s Spec) effectiveAuthored() string {
	if s.Authored == "" {
		return AuthoredModel
	}
	return s.Authored
}

// validateAttributes checks the declared payload shape and returns the set of
// names so idField can be resolved against it.
func (s Spec) validateAttributes() (map[string]bool, error) {
	seen := make(map[string]bool, len(s.Attributes))
	for _, a := range s.Attributes {
		if !attrNamePattern.MatchString(a.Name) {
			return nil, fmt.Errorf("card %q: attribute %q is invalid", s.Tag, a.Name)
		}
		if seen[a.Name] {
			return nil, fmt.Errorf("card %q: attribute %q is declared twice", s.Tag, a.Name)
		}
		seen[a.Name] = true
		switch a.Type {
		case "", AttrString, AttrNumber, AttrJSON:
		default:
			return nil, fmt.Errorf("card %q: attribute %q has unknown type %q", s.Tag, a.Name, a.Type)
		}
		if err := validateAttrBounds(s, a); err != nil {
			return nil, err
		}
	}
	return seen, nil
}

// validateAttrBounds checks the declared Min/Max of one attribute: they apply
// to numbers only (a bound on a string attribute is a manifest typo, and
// silently ignoring it would tell the author their range works), and a range
// that allows nothing is refused at declaration time rather than refusing every
// payload at chat time.
func validateAttrBounds(s Spec, a Attr) error {
	if a.Min == nil && a.Max == nil {
		return nil
	}
	if a.Type != AttrNumber {
		return fmt.Errorf("card %q: attribute %q: min/max only apply to number attributes", s.Tag, a.Name)
	}
	if a.Min != nil && a.Max != nil && *a.Min > *a.Max {
		return fmt.Errorf("card %q: attribute %q: min %d is greater than max %d", s.Tag, a.Name, *a.Min, *a.Max)
	}
	return nil
}

// intPtr is the tiny helper the built-in spec (and tests) use to declare a
// bound without a named local.
func intPtr(v int) *int { return &v }

// validateReadPath checks the read-path template independently so the main
// validation reads as one flat list of rules.
func (s Spec) validateReadPath() error {
	if s.ReadPath == "" {
		return nil
	}
	if !strings.HasPrefix(s.ReadPath, "/") || !strings.Contains(s.ReadPath, "{{id}}") {
		return fmt.Errorf("card %q: readPath must start with / and contain {{id}}", s.Tag)
	}
	return nil
}

// IDFieldName returns the attribute that carries the record id.
func (s Spec) IDFieldName() string {
	if s.IDField == "" {
		return "id"
	}
	return s.IDField
}

// Match is one card block found in a text block: the whole fence, from its
// opening line to its closing line.
//
// Parsed == false means the span was found but its payload is unusable. The
// caller MUST keep Raw in the visible text in that case.
type Match struct {
	Start int
	End   int
	Raw   string
	Tag   string
	Spec  Spec
	// Attrs holds the validated payload. Non-empty only when Parsed is true.
	Attrs map[string]any
	// Parsed reports whether the payload passed validation.
	Parsed bool
	// Reason is a short code describing why Parsed is false.
	Reason string
	// Text is the readable fallback for a parsed match: the spec's template
	// with attribute values substituted. Empty when Parsed is false.
	Text string
}

// Reason codes for an unusable block.
const (
	ReasonBadAttribute = "bad_attribute"
	ReasonMissingAttr  = "missing_attribute"
	// ReasonPlatformOnly means the block named a platform-authored card
	// (Spec.Authored == platform): only the platform may plant one, so a fence
	// the model wrote is refused and the raw text stays visible.
	ReasonPlatformOnly = "platform_only"
)

// Extract finds every card block in text: a card fence (see internal/blockfence)
// whose content is one JSON object naming a declared card and a payload its
// attributes accept.
//
// A block whose content is not an object, whose card is not declared, or whose
// payload fails validation still comes back, with Parsed == false and a
// Reason: the caller keeps Raw in the text, so the model's own words survive
// instead of vanishing. See the package comment.
func Extract(text string) []Match {
	if text == "" || !mayHoldCard(text) {
		return nil
	}
	var out []Match
	for _, f := range blockfence.Scan(text, blockfence.CardLanguage) {
		m := Match{Start: f.Start, End: f.End, Raw: f.Raw}
		tag, spec, attrs, reason := readCard(f.Content)
		m.Tag = tag
		m.Spec = spec
		if reason != "" {
			m.Reason = reason
			out = append(out, m)
			continue
		}
		m.Parsed = true
		m.Attrs = attrs
		m.Text = renderFallback(spec, attrs)
		out = append(out, m)
	}
	return out
}

// mayHoldCard is the cheap pre-filter: a card block needs a fence opener and
// the card language word somewhere in the text. The real work is the scan
// inside Extract.
func mayHoldCard(text string) bool {
	if !strings.Contains(text, "```") && !strings.Contains(text, "~~~") {
		return false
	}
	return strings.Contains(strings.ToLower(text), FenceLanguage)
}

// readCard turns the content of one card fence into a validated payload. On
// failure it still reports the tag it could read, so a caller can say which
// card went wrong.
func readCard(content string) (tag string, spec Spec, attrs map[string]any, reason string) {
	trimmed := strings.TrimSpace(content)
	// The content must be exactly one JSON object. json.Unmarshal rejects
	// anything after it; the leading brace rejects null, arrays and scalars,
	// which json.Unmarshal would otherwise decode or ignore.
	if trimmed == "" || trimmed[0] != '{' {
		return "", Spec{}, nil, ReasonBadAttribute
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return "", Spec{}, nil, ReasonBadAttribute
	}
	// The block has exactly two fields. An unknown one is a model writing the
	// shape of some other project's card (title, details) — its payload would
	// be dropped anyway, so say so by refusing the block.
	for k := range obj {
		if k != "card" && k != "data" {
			return "", Spec{}, nil, ReasonBadAttribute
		}
	}
	rawCard, ok := obj["card"]
	if !ok {
		return "", Spec{}, nil, ReasonBadAttribute
	}
	if err := json.Unmarshal(rawCard, &tag); err != nil || strings.TrimSpace(tag) == "" {
		return "", Spec{}, nil, ReasonBadAttribute
	}
	spec, declared := Get(tag)
	if !declared {
		return tag, Spec{}, nil, ReasonBadAttribute
	}
	if spec.effectiveAuthored() == AuthoredPlatform {
		// Only the platform may plant this card; a fence naming it is not a card.
		return tag, spec, nil, ReasonPlatformOnly
	}
	data := map[string]json.RawMessage{}
	if rawData, ok := obj["data"]; ok {
		// data is optional and defaults to {} when absent; when present it has
		// to be an object, so null is refused along with every other type.
		if err := json.Unmarshal(rawData, &data); err != nil || data == nil {
			return tag, spec, nil, ReasonBadAttribute
		}
	}
	attrs, reason = validateData(spec, data)
	return tag, spec, attrs, reason
}

// validateData checks a card payload against the spec's declared attributes
// and returns the values the card block carries. A built-in tag that declares a
// payload validator (nested JSON structure) is handed to that validator
// instead.
func validateData(spec Spec, data map[string]json.RawMessage) (map[string]any, string) {
	if spec.payloadValidate != nil {
		return spec.payloadValidate(data)
	}
	declared := make(map[string]Attr, len(spec.Attributes))
	for _, a := range spec.Attributes {
		declared[a.Name] = a
	}
	// Unknown keys are rejected rather than ignored: a typo in the model's
	// payload (id vs taskId) would otherwise produce an empty card.
	for name := range data {
		if _, ok := declared[name]; !ok {
			return nil, ReasonBadAttribute
		}
	}
	out := make(map[string]any, len(data))
	for _, a := range spec.Attributes {
		raw, ok := data[a.Name]
		if !ok || isBlank(raw) {
			if a.Required {
				return nil, ReasonMissingAttr
			}
			continue
		}
		v, err := parseAttrValue(a, raw)
		if err != nil {
			return nil, ReasonBadAttribute
		}
		out[a.Name] = v
	}
	return out, ""
}

// parseAttrValue parses and range-checks ONE present (non-blank) attribute
// value. It is the single implementation of the attribute rules — the chat
// payload (validateData) and the manifest's preview sample (ValidateAttrValue,
// called by internal/apphost) both run through it, so the two can never
// disagree about what a number or a string is.
func parseAttrValue(a Attr, raw json.RawMessage) (any, error) {
	if a.Type == AttrJSON {
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, errors.New("must be valid JSON")
		}
		return v, nil
	}
	if a.Type == AttrNumber {
		// ParseInt accepts a plain integer literal only: a JSON string "3", a
		// fraction 1.5, true and null are all refused right here.
		n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil {
			return nil, errors.New("must be an integer")
		}
		if a.Min != nil && n < int64(*a.Min) {
			return nil, fmt.Errorf("must be at least %d", *a.Min)
		}
		if a.Max != nil && n > int64(*a.Max) {
			return nil, fmt.Errorf("must be at most %d", *a.Max)
		}
		return n, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, errors.New("must be a string")
	}
	return s, nil
}

// ValidateAttrValue reports whether raw is an acceptable value for the declared
// attribute a (type and declared bounds). A blank value (absent / null / empty
// string) is NOT judged here — whether blank counts as missing is the caller's
// required/optional decision (see validateData's isBlank branch).
func ValidateAttrValue(a Attr, raw json.RawMessage) error {
	_, err := parseAttrValue(a, raw)
	return err
}

// isBlank reports whether a JSON value carries no content: absent, null, or an
// empty (whitespace-only) string. A blank value counts as missing, so a
// required attribute written as "" gets the same answer as one left out.
func isBlank(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return true
	}
	if s[0] == '"' {
		var v string
		return json.Unmarshal(raw, &v) == nil && strings.TrimSpace(v) == ""
	}
	return false
}

// FormatExample renders the canonical example of a card block for spec: a
// fence whose data fills in every declared attribute, numbers with 1 and
// strings with {{name}} for the model to replace.
//
// The prompt fragments and the app detail page both use it, so the shape a
// reader is shown is always one Extract accepts.
func FormatExample(spec Spec) string {
	// A built-in card with a nested payload carries its own canonical example:
	// synthesizing one from an attribute list cannot express the shape.
	if spec.payloadExample != "" {
		return "```" + FenceLanguage + "\n" + spec.payloadExample + "\n```"
	}
	var b strings.Builder
	b.WriteString(`{"card":`)
	b.WriteString(jsonString(spec.Tag))
	if len(spec.Attributes) == 0 {
		b.WriteString(`,"data":{}}`)
	} else {
		b.WriteString(`,"data":{`)
		for i, a := range spec.Attributes {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(jsonString(a.Name))
			b.WriteByte(':')
			if a.Type == AttrNumber {
				// A number cannot carry a {{name}} placeholder: the example has
				// to stay valid JSON — and it has to satisfy the declared bounds,
				// or the prompt would teach the model a block the platform then
				// refuses.
				b.WriteString(strconv.Itoa(exampleNumber(a)))
			} else {
				b.WriteString(jsonString("{{" + a.Name + "}}"))
			}
		}
		b.WriteString("}}")
	}
	return "```" + FenceLanguage + "\n" + b.String() + "\n```"
}

// exampleNumber picks a value the declared bounds accept: 1 unless a bound
// rules it out (min: 3 → 3, max: 0 → 0). See FormatExample.
func exampleNumber(a Attr) int {
	v := 1
	if a.Min != nil && v < *a.Min {
		v = *a.Min
	}
	if a.Max != nil && v > *a.Max {
		v = *a.Max
	}
	return v
}

// jsonString quotes s as a JSON string. Marshaling a string cannot fail.
func jsonString(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func renderFallback(spec Spec, attrs map[string]any) string {
	tmpl := strings.TrimSpace(spec.Fallback)
	if tmpl == "" {
		tmpl = spec.Title
	}
	if tmpl == "" {
		tmpl = spec.Tag
	}
	for k, v := range attrs {
		tmpl = strings.ReplaceAll(tmpl, "{{"+k+"}}", fmt.Sprint(v))
	}
	return strings.TrimSpace(tmpl)
}

// Segment is one piece of a split text block: either plain text or a card.
type Segment struct {
	Text  string
	Match *Match
}

// Split cuts text into ordered segments around the PARSED matches. Unparsed
// matches stay in the surrounding text: their raw markup is the only copy of
// what the model meant.
func Split(text string, matches []Match) []Segment {
	if len(matches) == 0 {
		return []Segment{{Text: text}}
	}
	var out []Segment
	cursor := 0
	for i := range matches {
		m := &matches[i]
		if !m.Parsed {
			continue
		}
		if m.Start > cursor {
			out = append(out, Segment{Text: text[cursor:m.Start]})
		}
		out = append(out, Segment{Match: m})
		cursor = m.End
	}
	if cursor < len(text) {
		out = append(out, Segment{Text: text[cursor:]})
	}
	return out
}

// Strip removes every PARSED span, leaving unparsed markup untouched.
func Strip(text string, matches []Match) string {
	segs := Split(text, matches)
	var b strings.Builder
	for _, s := range segs {
		if s.Match == nil {
			b.WriteString(s.Text)
		}
	}
	return b.String()
}
