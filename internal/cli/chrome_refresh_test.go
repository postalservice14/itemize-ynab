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
)

// fakeChrome stands in for the Chrome cookie reader.
type fakeChrome struct {
	cookies   map[string]string
	fresh     bool
	err       error
	calls     int
	profile   string
	newerThan time.Time
}

func (f *fakeChrome) read(_ context.Context, profile string, newerThan time.Time) (map[string]string, bool, error) {
	f.calls++
	f.profile, f.newerThan = profile, newerThan
	return f.cookies, f.fresh, f.err
}

func chromeSession() map[string]string {
	return map[string]string{"CID": curlCookieA, "SPID": curlCookieB, "auth": curlCookieC}
}

func newChromeHarness(t *testing.T, chrome *fakeChrome) (*wmHarness, string) {
	t.Helper()
	h := newWMHarness(t)
	h.chrome = chrome
	h.writeConfig("  chrome_profile: \"Profile 1\"\n")
	h.script()
	return h, filepath.Join(h.dir, "cookies.json")
}

func TestWalmart_refreshesCookiesFromChromeAndRunsInOneCommand(t *testing.T) {
	chrome := &fakeChrome{cookies: chromeSession(), fresh: true}
	h, store := newChromeHarness(t, chrome)

	r := h.run("walmart", "-days", "14")

	require.Equal(t, 0, r.code, r.stderr)
	assert.Contains(t, r.stdout, "1 categorized, 1 split_in_place")
	assert.Equal(t, "Profile 1", chrome.profile)
	assert.True(t, chrome.newerThan.IsZero(), "with no store yet, any Chrome session is newer")
	data, err := os.ReadFile(store) //nolint:gosec // a path inside t.TempDir()
	require.NoError(t, err)
	assert.Contains(t, string(data), curlCookieC)
	assertNoCookieValues(t, r)
}

func TestWalmart_keepsTheStoreWhenChromeIsNotNewer(t *testing.T) {
	chrome := &fakeChrome{}
	h, store := newChromeHarness(t, chrome)
	require.NoError(t, os.WriteFile(store, []byte("{}"), 0o600))
	info, err := os.Stat(store)
	require.NoError(t, err)

	r := h.run("walmart")

	require.Equal(t, 0, r.code, r.stderr)
	assert.True(t, chrome.newerThan.Equal(info.ModTime()))
	data, err := os.ReadFile(store) //nolint:gosec // a path inside t.TempDir()
	require.NoError(t, err)
	assert.Equal(t, "{}", string(data))
}

func TestWalmart_chromeFailureFallsBackToAnExistingStore(t *testing.T) {
	signedOut := chromeSession()
	delete(signedOut, "auth")
	for name, chrome := range map[string]*fakeChrome{
		"unreadable": {err: errors.New("keychain denied")},
		"signed out": {cookies: signedOut, fresh: true},
	} {
		t.Run(name, func(t *testing.T) {
			h, store := newChromeHarness(t, chrome)
			require.NoError(t, os.WriteFile(store, []byte("{}"), 0o600))

			r := h.run("walmart")

			require.Equal(t, 0, r.code, r.stderr)
			assert.Contains(t, r.stderr, "level=WARN")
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

func TestWalmart_neverReadsChromeUnlessConfigured(t *testing.T) {
	h := newWMHarness(t)
	h.chrome = &fakeChrome{}
	h.script()

	r := h.run("walmart")

	require.Equal(t, 0, r.code, r.stderr)
	assert.Zero(t, h.chrome.calls)
}
