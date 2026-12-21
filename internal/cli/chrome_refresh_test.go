package cli_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/postalservice14/itemize-ynab/internal/adapters/walmart"
)

var (
	oldSession = time.Date(2026, time.December, 20, 8, 0, 0, 0, time.UTC)
	newSession = oldSession.Add(time.Hour)
)

// fakeChrome stands in for the Chrome cookie reader.
type fakeChrome struct {
	cookies   map[string]string
	updated   time.Time
	err       error
	calls     int
	profile   string
	newerThan time.Time
}

func (f *fakeChrome) read(_ context.Context, profile string, newerThan time.Time) (map[string]string, time.Time, error) {
	f.calls++
	f.profile, f.newerThan = profile, newerThan
	if f.err != nil || !f.updated.After(newerThan) {
		return nil, f.updated, f.err
	}
	return f.cookies, f.updated, nil
}

func walmartSession(auth string) map[string]string {
	return map[string]string{"CID": curlCookieA, "SPID": curlCookieB, "auth": auth}
}

func newChromeHarness(t *testing.T, chrome *fakeChrome) (*wmHarness, string) {
	t.Helper()
	h := newWMHarness(t)
	h.chrome = chrome
	h.writeConfig("  chrome_profile: \"Profile 1\"\n")
	h.script()
	return h, filepath.Join(h.dir, "cookies.json")
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // a path inside t.TempDir()
	require.NoError(t, err)
	return string(data)
}

func TestWalmart_refreshesCookiesFromChromeAndRunsInOneCommand(t *testing.T) {
	chrome := &fakeChrome{cookies: walmartSession(curlCookieC), updated: newSession}
	h, store := newChromeHarness(t, chrome)

	r := h.run("walmart", "-days", "14")

	require.Equal(t, 0, r.code, r.stderr)
	assert.Contains(t, r.stdout, "1 categorized, 1 split_in_place")
	assert.Equal(t, "Profile 1", chrome.profile)
	assert.True(t, chrome.newerThan.IsZero(), "with no store yet, any Chrome session is newer")
	assert.Contains(t, readFile(t, store), curlCookieC)
	assert.Contains(t, r.stderr, "refreshed from chrome")
	assertNoCookieValues(t, r)
}

func TestWalmart_newerChromeSessionWinsOverARecentlyWrittenStore(t *testing.T) {
	chrome := &fakeChrome{cookies: walmartSession(curlCookieC), updated: newSession}
	h, store := newChromeHarness(t, chrome)
	// The file's modification time is now, but the session in it is older.
	require.NoError(t, walmart.ReplaceCookies(store, walmartSession("old-auth"), oldSession))

	r := h.run("walmart")

	require.Equal(t, 0, r.code, r.stderr)
	assert.Contains(t, readFile(t, store), curlCookieC)
	assert.NotContains(t, readFile(t, store), "old-auth")
}

func TestWalmart_keepsTheStoreWhenChromeIsNotNewerAndSaysSo(t *testing.T) {
	h, store := newChromeHarness(t, &fakeChrome{updated: oldSession})
	require.NoError(t, walmart.ReplaceCookies(store, walmartSession("kept"), newSession))

	r := h.run("walmart")

	require.Equal(t, 0, r.code, r.stderr)
	assert.Contains(t, readFile(t, store), "kept")
	assert.Contains(t, r.stderr, "level=INFO msg=\"chrome has no newer walmart session")
}

func TestWalmart_chromeFailureFallsBackToAnExistingStore(t *testing.T) {
	signedOut := walmartSession("")
	for name, chrome := range map[string]*fakeChrome{
		"unreadable": {err: errors.New("keychain denied")},
		"signed out": {cookies: signedOut, updated: newSession},
	} {
		t.Run(name, func(t *testing.T) {
			h, store := newChromeHarness(t, chrome)
			require.NoError(t, walmart.ReplaceCookies(store, walmartSession("kept"), oldSession))

			r := h.run("walmart")

			require.Equal(t, 0, r.code, r.stderr)
			assert.Contains(t, r.stderr, "level=WARN")
			assert.Contains(t, readFile(t, store), "kept")
			assertNoCookieValues(t, r)
		})
	}
}

func TestWalmart_chromeFailureWithoutAStoreExitsOne(t *testing.T) {
	h, _ := newChromeHarness(t, &fakeChrome{err: errors.New("keychain denied")})

	r := h.run("walmart")

	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.stderr, "keychain denied")
	h.untouched()
}

func TestWalmart_saysWhenChromeIsNotConfiguredAndNeverReadsIt(t *testing.T) {
	h := newWMHarness(t)
	h.chrome = &fakeChrome{}
	h.script()

	r := h.run("walmart")

	require.Equal(t, 0, r.code, r.stderr)
	assert.Zero(t, h.chrome.calls)
	assert.Contains(t, r.stderr, "walmart.chrome_profile is not set")
}
