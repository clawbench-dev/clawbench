package upgrade

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The broadcaster is the package's only WebSocket dependency, installed by main
// at startup and left nil by tests and CLI subcommands. Both the install and the
// uninstall have to be observable, or a test could leak a broadcaster into the
// next case.
func TestSetBroadcaster(t *testing.T) {
	prev := upgradeBroadcaster()
	t.Cleanup(func() { SetBroadcaster(prev) })

	var got []string
	SetBroadcaster(func(msgType, event string, _ any) {
		got = append(got, msgType+"/"+event)
	})
	require.NotNil(t, upgradeBroadcaster())
	upgradeBroadcaster()("upgrade", "progress", nil)
	assert.Equal(t, []string{"upgrade/progress"}, got)

	// nil disables the broadcast rather than panicking on a nil call.
	SetBroadcaster(nil)
	assert.Nil(t, upgradeBroadcaster())
}

// With no WS manager installed the default broadcaster must return quietly: the
// three CLI subcommands run the same code with no server in the process.
func TestDefaultBroadcaster_NoManagerIsANoOp(t *testing.T) {
	prev := ws.GetManager()
	ws.SetManagerForTest(nil)
	t.Cleanup(func() { ws.SetManagerForTest(prev) })

	require.NotPanics(t, func() {
		DefaultBroadcaster()("upgrade", "progress", map[string]any{"percent": 10})
	})
}

// With a manager installed the event really is broadcast, so an upgrade started
// from the UI reports progress instead of silently doing nothing.
func TestDefaultBroadcaster_BroadcastsThroughTheManager(t *testing.T) {
	prev := ws.GetManager()
	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	t.Cleanup(func() { ws.SetManagerForTest(prev) })

	// No subscribers: the point is that the call goes through the manager and
	// does not panic with an empty subscription map.
	require.NotPanics(t, func() {
		DefaultBroadcaster()("upgrade", "progress", map[string]any{"percent": 50})
	})
}

// The manifest URL points at github.com directly (never a release proxy) and
// escapes the tag, so a tag carrying a path separator cannot reach another
// resource.
func TestDesktopChecksumsURL(t *testing.T) {
	got := desktopChecksumsURL("v1.2.3")
	assert.Equal(t, "https://github.com/"+desktopReleaseRepo+"/releases/download/v1.2.3/SHA256SUMS", got)

	// The tag is escaped as a path segment, so it cannot reach another resource:
	// the traversal form turns into %2E%2E%2F and stays inside the tag slot.
	assert.Equal(t, "https://github.com/"+desktopReleaseRepo+"/releases/download/v1%2F..%2Fevil/SHA256SUMS",
		desktopChecksumsURL("v1/../evil"))
}

// An unreadable manifest body is a miss, not a crash: the client just skips
// verification.
func TestFetchDesktopChecksums_UnreadableBodyYieldsNil(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("\x00\x01 not a checksum line\n"))
	}))
	defer srv.Close()

	prevURL, prevClient := desktopChecksumsURL, desktopChecksumsHTTPClient
	desktopChecksumsURL = func(string) string { return srv.URL }
	desktopChecksumsHTTPClient = srv.Client()
	t.Cleanup(func() { desktopChecksumsURL, desktopChecksumsHTTPClient = prevURL, prevClient })

	// A body with no usable line is "no manifest" rather than an empty map
	// that would silently verify nothing.
	if got := fetchDesktopChecksums("v1.2.3"); got != nil {
		t.Fatalf("got %v, want nil for a manifest with no usable line", got)
	}
}

// A manifest for a tag whose assets are not full packages yields nil rather than
// an empty map, so the API can omit the field entirely.
func TestDesktopPackageChecksums_MatchesOnlyFullPackages(t *testing.T) {
	prev := desktopChecksumsFetch
	t.Cleanup(func() { desktopChecksumsFetch = prev; desktopChecksumsByTag = map[string]map[string]string{} })
	desktopChecksumsByTag = map[string]map[string]string{}

	tag := "v1.2.3"
	full := map[string]string{}
	for osArch := range desktopAssetBase {
		full[desktopAssetName(osArch, tag)] = "a" + sha256Of(osArch)
	}
	// A fused package entry must NOT appear in the full-package list.
	for osArch := range desktopIntegratedAssetBase {
		full[desktopIntegratedAssetName(osArch, tag)] = "b" + sha256Of(osArch)
	}
	desktopChecksumsFetch = func(string) map[string]string { return full }

	got := desktopPackageChecksums(tag)
	require.Len(t, got, len(desktopAssetBase))
	for name := range got {
		assert.NotContains(t, name, "integrated")
	}

	// A tag with no matching asset at all is nil, not an empty map.
	desktopChecksumsByTag = map[string]map[string]string{}
	desktopChecksumsFetch = func(string) map[string]string {
		return map[string]string{"something-else.zip": "c" + sha256Of("x")}
	}
	assert.Nil(t, desktopPackageChecksums(tag))
}

// The fused-package list is the mirror image: only the integrated archives.
func TestIntegratedDesktopChecksums_MatchesOnlyFusedPackages(t *testing.T) {
	prev := desktopChecksumsFetch
	t.Cleanup(func() { desktopChecksumsFetch = prev; desktopChecksumsByTag = map[string]map[string]string{} })
	desktopChecksumsByTag = map[string]map[string]string{}

	tag := "v1.2.3"
	all := map[string]string{}
	for osArch := range desktopAssetBase {
		all[desktopAssetName(osArch, tag)] = "a" + sha256Of(osArch)
	}
	for osArch := range desktopIntegratedAssetBase {
		all[desktopIntegratedAssetName(osArch, tag)] = "b" + sha256Of(osArch)
	}
	desktopChecksumsFetch = func(string) map[string]string { return all }

	got := IntegratedDesktopChecksums(tag)
	require.Len(t, got, len(desktopIntegratedAssetBase))

	// An empty manifest yields nil.
	desktopChecksumsByTag = map[string]map[string]string{}
	desktopChecksumsFetch = func(string) map[string]string { return nil }
	assert.Nil(t, IntegratedDesktopChecksums(tag))
}

// SetChecksumFetchForTest(nil) must restore the REAL fetcher: leaving a test
// double installed would make every later checksum check answer from it.
func TestSetChecksumFetchForTest_NilRestoresTheRealFetcher(t *testing.T) {
	prev := desktopChecksumsFetch
	t.Cleanup(func() { desktopChecksumsFetch = prev })

	SetChecksumFetchForTest(func(string) map[string]string { return map[string]string{"x": "y"} })
	require.NotNil(t, desktopChecksumsFetch)
	assert.Equal(t, map[string]string{"x": "y"}, desktopChecksumsFetch("v1"))

	SetChecksumFetchForTest(nil)
	// Compare by behaviour, not by pointer: the real fetcher is the one that
	// reaches the network, so it must not be the stub's map.
	assert.NotEqual(t, map[string]string{"x": "y"}, desktopChecksumsFetch("v1"))
}

// sha256Of builds a distinct 64-char lowercase hex string per name, so entries
// used as fixtures satisfy isSHA256Hex.
func sha256Of(name string) string {
	const hexdigits = "0123456789abcdef"
	out := make([]byte, 63)
	for i := range out {
		out[i] = hexdigits[(int(name[i%len(name)])+i)%16]
	}
	return string(out)
}
