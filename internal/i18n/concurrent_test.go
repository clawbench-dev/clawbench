package i18n

import (
	"sync"
	"testing"
)

// TestConcurrentLocalize hammers the read path that a Windows CI run crashed
// on: `fatal error: concurrent map read and map write` inside go-i18n's
// MessageTemplate.execute (i18n/message_template.go:74), reached from
// TestDownloadFailureText -> common.T -> i18n.T.
//
// The crash dump showed no goroutine writing the map, and the only writers in
// this repository are the two ParseMessageFileBytes calls in init(); go-i18n
// itself builds PluralTemplates once and never mutates it afterwards. So the
// expectation pinned here is: the whole read path — bundle lookup, plural
// form selection, template execution (internal.Template.parseOnce) — is safe
// to run from many goroutines at once, and no later change to this package
// may introduce a lazy write under a read.
//
// Run with -race: `go test -race ./internal/i18n/ -run TestConcurrentLocalize`.
func TestConcurrentLocalize(t *testing.T) {
	locales := []string{"zh", "en", "zh-CN", "en-US", "", "fr"}

	// Expected results, resolved once up front so the assertions themselves do
	// not race with the goroutines below.
	plain := map[string]string{}
	counted := map[string]string{}
	tooLarge := map[string]string{}
	for _, loc := range locales {
		l := LocalizerForLocale(loc)
		plain[loc] = T(l, "PushFileDownloadFailed")
		counted[loc] = T(l, "PushFilesDownloadFailed", map[string]any{"Count": 2})
		tooLarge[loc] = T(l, "PushFileTooLarge", map[string]any{"MaxMB": 100})
	}

	const (
		goroutines = 32
		iterations = 200
	)

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(g int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				loc := locales[(g+i)%len(locales)]
				l := LocalizerForLocale(loc)

				if got := T(l, "PushFileDownloadFailed"); got != plain[loc] {
					t.Errorf("locale %q: PushFileDownloadFailed = %q, want %q", loc, got, plain[loc])
				}
				if got := T(l, "PushFilesDownloadFailed", map[string]any{"Count": 2}); got != counted[loc] {
					t.Errorf("locale %q: PushFilesDownloadFailed = %q, want %q", loc, got, counted[loc])
				}
				if got := T(l, "PushFileTooLarge", map[string]any{"MaxMB": 100}); got != tooLarge[loc] {
					t.Errorf("locale %q: PushFileTooLarge = %q, want %q", loc, got, tooLarge[loc])
				}
			}
		}(g)
	}
	wg.Wait()
}

// TestConcurrentLocalizer mixes the two entry points (the per-request Localizer
// and LocalizerForLocale) with the background helper, so the whole public
// surface is exercised concurrently, not just one function.
func TestConcurrentLocalizer(t *testing.T) {
	const goroutines = 16
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				if g%2 == 0 {
					_ = BackgroundText("SessionNotRunning")
				} else {
					_ = LocalizerForLocale("zh-CN")
					_ = T(LocalizerForLocale("en-US"), "SessionLimitReached", map[string]any{"MaxCount": 50})
				}
			}
		}(g)
	}
	wg.Wait()
}
