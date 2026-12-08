package service

import (
	"context"
	"fmt"
	"log/slog"

	"clawbench/internal/forge"
	"clawbench/internal/model"
)

// ForgeNotifier is the interface the dispatcher uses to push to IM robots. It is
// injected so the service package does not import the push backends directly
// (matching the existing push wiring) and so tests can substitute a fake.
type ForgeNotifier interface {
	// PushForgeEvent delivers a forge event to IM subscribers. Returns true when
	// at least one channel accepted it.
	PushForgeEvent(event ForgeEvent, item forge.Item) bool
}

// ForgeBroadcaster broadcasts a WS event to connected clients. Injected to avoid
// importing the ws package's concrete manager in tests.
type ForgeBroadcaster func(msg any)

// ForgeEventDispatcher implements ForgeChangeSink: it turns derived events into
// user-visible notifications (WS broadcast + IM push), gated by the global
// notification toggles.
//
// Crucially, the unread count is NOT gated by those toggles — it is written by
// the syncer's event persistence, independent of whether a notification was
// sent. This is what prevents "all toggles off ⇒ badge permanently dead while
// events keep happening".
type ForgeEventDispatcher struct {
	cfgFn       func() model.Config
	broadcaster ForgeBroadcaster
	notifier    ForgeNotifier
}

// NewForgeEventDispatcher builds a dispatcher.
func NewForgeEventDispatcher(cfgFn func() model.Config, broadcaster ForgeBroadcaster, notifier ForgeNotifier) *ForgeEventDispatcher {
	return &ForgeEventDispatcher{cfgFn: cfgFn, broadcaster: broadcaster, notifier: notifier}
}

// HandleChange is invoked once per freshly derived event.
//
// The WS broadcast is NOT gated by the notification toggles: the unread badge
// answers "are there new changes", not "did we notify", so it must keep working
// with every toggle off. Gating the broadcast here would also strand the badge,
// since the frontend learns about new events from this message.
func (d *ForgeEventDispatcher) HandleChange(_ context.Context, repo ForgeRepoRef, item forge.Item, change forge.Change) {
	cfg := d.cfgFn()

	event := ForgeEvent{
		Platform:  repo.Platform,
		Host:      repo.Host,
		Owner:     repo.Owner,
		Repo:      repo.Repo,
		ItemType:  string(item.Type),
		Number:    item.Number,
		EventType: string(change.Type),
		Payload:   item.URL,
	}

	// Always broadcast: this is what keeps the unread badge live. The event has
	// already been persisted by the syncer, so the stored count is authoritative
	// regardless of the notification decision below.
	if d.broadcaster != nil {
		d.broadcaster(map[string]any{
			contentKeyType: "forge_event",
			// Explicit snake_case identity rather than marshaling the ForgeEvent
			// struct: that struct carries no json tags, so it would serialize as
			// PascalCase ("EventType") and leak internal bookkeeping columns
			// (DedupeKey, ItemKey). The frontend consumes these keys by name.
			"event": map[string]any{
				"platform":   event.Platform,
				"host":       event.Host,
				"owner":      event.Owner,
				"repo":       event.Repo,
				"item_type":  event.ItemType,
				"number":     event.Number,
				"event_type": event.EventType,
				// The CI run id, for pipelines only (0 otherwise). A pipeline
				// event carries Number 0 for every run, so without this the
				// frontend cannot name which run changed — it could only open
				// the Pipelines tab and leave the user to find the row. With it,
				// the notification click can deep-link to that run's detail
				// (and mark it read, whose key is "pipeline/run:<id>").
				"run_id": change.PipelineRunID,
				// The project that has this repository bound. The unread badge
				// and the forge panel are project-scoped, so a notification
				// clicked while another project is active must first switch to
				// this one — otherwise it lands on a panel where the row does
				// not exist. Empty when no binding could be attributed; the
				// frontend treats that as "stay on the current project".
				"project_path": repo.ProjectPath,
			},
			"item": map[string]any{
				contentKeyType:  string(item.Type),
				"number":        item.Number,
				contentKeyTitle: item.Title,
				"url":           item.URL,
				"state":         string(item.State),
				"author":        item.Author.Login,
			},
		})
	}

	// IM push is what the toggles control — a user who muted "commented" still
	// wants the badge, just not a robot message.
	if !d.notifyEnabled(cfg, change.Type) {
		slog.Debug("forge event IM push suppressed by notification toggle",
			slog.String("repo", repo.Key()),
			slog.String("event", string(change.Type)))
		return
	}

	if d.notifier != nil {
		if d.notifier.PushForgeEvent(event, item) {
			slog.Debug("forge event pushed to IM", slog.String("event", string(change.Type)))
		}
	}
}

// FormatForgeEventMessage renders a forge event as an IM-ready title + body.
// It lives in the service package so the wording is shared by every push
// backend, while the backends own only the transport.
//
// Localized from model.Language (the dispatcher runs on a background goroutine
// with no HTTP request in scope, like the other push strings).
func FormatForgeEventMessage(event ForgeEvent, item forge.Item) (title, body string) {
	kind := eventContextText("ForgeEventItemIssue")
	switch event.ItemType {
	case string(forge.ItemTypeChangeRequest):
		kind = eventContextText("ForgeEventItemChangeRequest")
	case string(forge.ItemTypePipeline):
		// A pipeline belongs to the repository, not to an item. Rendering it as
		// an issue/PR would produce "合并请求 #0", which is meaningless.
		kind = eventContextText("ForgeEventItemPipeline")
	}
	verb := map[string]string{
		string(forge.EventOpened):    eventContextText("ForgeEventOpened"),
		string(forge.EventClosed):    eventContextText("ForgeEventClosed"),
		string(forge.EventMerged):    eventContextText("ForgeEventMerged"),
		string(forge.EventReopened):  eventContextText("ForgeEventReopened"),
		string(forge.EventCommented): eventContextText("ForgeEventCommented"),
		string(forge.EventPipeline):  eventContextText("ForgeEventPipelineDone"),
	}[event.EventType]
	if verb == "" {
		verb = event.EventType
	}

	labelRepo := eventContextText("ForgeEventLabelRepo")
	labelEvent := eventContextText("ForgeEventLabelEvent")
	sep := eventContextSeparator()

	// The body deliberately does NOT repeat the title as a heading: the IM
	// backends place the title themselves (DingTalk in the card text, Feishu in
	// the card header, WeChat as the first line). Repeating it here made Feishu
	// and WeChat show it twice.
	//
	// A pipeline has no item number, so its heading omits the "#0" that would
	// otherwise be rendered.
	if event.ItemType == string(forge.ItemTypePipeline) {
		title = fmt.Sprintf("%s %s %s", event.Owner+"/"+event.Repo, kind, verb)
		body = fmt.Sprintf("**%s**%s%s/%s\n\n**%s**%s%s\n\n**%s**%s%s",
			labelRepo, sep, event.Owner, event.Repo, kind, sep, item.Title, labelEvent, sep, verb)
	} else {
		title = fmt.Sprintf("%s %s #%d %s", event.Owner+"/"+event.Repo, kind, event.Number, verb)
		body = fmt.Sprintf("**%s**%s%s/%s\n\n**%s**%s#%d %s\n\n**%s**%s%s",
			labelRepo, sep, event.Owner, event.Repo, kind, sep, event.Number, item.Title, labelEvent, sep, verb)
	}

	if item.Author.Login != "" {
		body += fmt.Sprintf("\n\n**%s**%s%s", eventContextText("ForgeEventLabelAuthor"), sep, item.Author.Login)
	}
	if item.URL != "" {
		body += fmt.Sprintf("\n\n[%s](%s)", eventContextText("ForgeEventViewDetail"), item.URL)
	}
	return title, body
}

// notifyEnabled reports whether the given event type should notify, based on
// the global toggles.
func (d *ForgeEventDispatcher) notifyEnabled(cfg model.Config, t forge.EventType) bool {
	n := cfg.Forge.Notify
	switch t {
	case forge.EventOpened:
		return n.Opened
	case forge.EventClosed:
		return n.Closed
	case forge.EventMerged:
		return n.Merged
	case forge.EventReopened:
		return n.Reopened
	case forge.EventCommented:
		return n.Commented
	case forge.EventPipeline:
		return n.Pipeline
	default:
		return false
	}
}
