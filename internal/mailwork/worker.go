package mailwork

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"clawbench/internal/mailstore"
	"clawbench/internal/model"
)

const (
	// mailSyncInterval is the fallback poll interval, used when the config has
	// no value (tests, or an install whose config predates the setting). The
	// live value is `mail.sync_interval_minutes` — a constant nobody can find
	// was worse than a configurable one, but a setting without a sane default
	// is worse still.
	mailSyncInterval = 3 * time.Minute
	// mailSyncStartupDelay lets the server finish booting before the first
	// IMAP connection is opened. Internal, deliberately not configurable.
	mailSyncStartupDelay = 20 * time.Second
	// mailSyncAccountTimeout bounds one account's whole sync pass. Internal:
	// it exists so one stuck mailbox cannot block the others forever.
	mailSyncAccountTimeout = 5 * time.Minute
)

// MailSyncWorker polls every enabled account in the background.
type MailSyncWorker struct {
	stopCh   chan struct{}
	doneCh   chan struct{}
	stopOnce sync.Once
	mu       sync.Mutex
	running  bool
	interval time.Duration
	startup  time.Duration
}

var (
	globalMailWorker   *MailSyncWorker
	globalMailWorkerMu sync.Mutex
)

// StartMailSyncWorker starts the singleton poller. It is a no-op when the
// database has no mail accounts, and safe to call twice.
func StartMailSyncWorker() {
	globalMailWorkerMu.Lock()
	defer globalMailWorkerMu.Unlock()
	if globalMailWorker != nil {
		return
	}
	w := &MailSyncWorker{
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
		interval: mailSyncInterval,
		startup:  mailSyncStartupDelay,
	}
	globalMailWorker = w
	w.start()
}

// StopMailSyncWorker stops the poller and waits for the current pass to end.
func StopMailSyncWorker() {
	globalMailWorkerMu.Lock()
	w := globalMailWorker
	globalMailWorker = nil
	globalMailWorkerMu.Unlock()
	if w != nil {
		w.stop()
	}
}

func (w *MailSyncWorker) start() {
	w.mu.Lock()
	if w.running {
		w.mu.Unlock()
		return
	}
	w.running = true
	w.mu.Unlock()
	go w.run()
}

func (w *MailSyncWorker) stop() {
	w.stopOnce.Do(func() { close(w.stopCh) })
	<-w.doneCh
	w.mu.Lock()
	w.running = false
	w.mu.Unlock()
}

func (w *MailSyncWorker) run() {
	defer close(w.doneCh)

	select {
	case <-time.After(w.startup):
	case <-w.stopCh:
		return
	}

	w.tick()
	for {
		// Re-read the interval every round instead of running a fixed ticker:
		// changing the setting then takes effect on the next poll, without
		// restarting the worker (and without restarting the server).
		select {
		case <-w.stopCh:
			return
		case <-time.After(w.effectiveInterval()):
			w.tick()
		}
	}
}

// effectiveInterval returns the configured poll interval.
//
// `w.interval` is the fallback and stays the field tests inject, so a config
// without the key keeps the historical three minutes. Only the worker goroutine
// touches it after construction.
func (w *MailSyncWorker) effectiveInterval() time.Duration {
	if minutes := model.ConfigInstance.Mail.SyncIntervalMinutes; minutes > 0 {
		w.interval = time.Duration(minutes) * time.Minute
	}
	if w.interval <= 0 {
		w.interval = mailSyncInterval
	}
	return w.interval
}

func (w *MailSyncWorker) tick() {
	// The master switch is a real disable, not just a hidden tab: while it is
	// off the worker must not open a single IMAP connection. Email-triggered
	// tasks are evaluated inside this same sync pass, so they stop with it.
	// Accounts are left untouched — turning the switch back on resumes syncing
	// on the next tick.
	if !model.ConfigInstance.Mail.Enabled {
		return
	}
	accounts, err := mailstore.ListMailAccounts()
	if err != nil {
		slog.Warn("mail: list accounts failed", "error", err)
		return
	}
	for _, a := range accounts {
		if !a.Enabled {
			continue
		}
		select {
		case <-w.stopCh:
			return
		default:
		}
		ctx, cancel := context.WithTimeout(context.Background(), mailSyncAccountTimeout)
		result, err := SyncMailAccount(ctx, a.ID)
		cancel()
		if err != nil {
			slog.Warn("mail: sync failed", "account", a.ID, "error", err)
			continue
		}
		if result.NewMessages > 0 {
			slog.Info("mail: synced", "account", a.ID, "new", result.NewMessages,
				"folders", result.Folders)
		}
	}
}
