package walmart

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func session(auth string) map[string]string {
	return map[string]string{"CID": "c", "SPID": "s", "auth": auth}
}

func TestReplaceCookies_writesAStoreTheClientLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "cookies.json")

	require.NoError(t, ReplaceCookies(path, session(`it's "quoted"; ok`), time.Now()))

	client, err := NewClient(path)
	require.NoError(t, err)
	assert.Equal(t, session(`it's "quoted"; ok`), client.ExportCookies())
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temporary file is left")
}

func TestReplaceCookies_dropsOldCookiesAndKeepsTheRequestProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cookies.json")
	old := `{"cookies":{"stale":{"value":"x"}},"request_profile":{"get_order_hash":"abc","headers":{"user-agent":"UA"}}}`
	require.NoError(t, os.WriteFile(path, []byte(old), 0o600))

	require.NoError(t, ReplaceCookies(path, session("a"), time.Now()))

	client, err := NewClient(path)
	require.NoError(t, err)
	assert.Equal(t, session("a"), client.ExportCookies())
	data, err := os.ReadFile(path) //nolint:gosec // a path inside t.TempDir()
	require.NoError(t, err)
	assert.Contains(t, string(data), `"get_order_hash": "abc"`)
	assert.Contains(t, string(data), `"user-agent": "UA"`)
}

func TestReplaceCookies_signedOutSessionLeavesTheStoreAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cookies.json")
	require.NoError(t, os.WriteFile(path, []byte("old"), 0o600))

	err := ReplaceCookies(path, map[string]string{"CID": "SECRET", "SPID": "s"}, time.Now())

	require.ErrorContains(t, err, "auth")
	assert.NotContains(t, err.Error(), "SECRET")
	data, readErr := os.ReadFile(path) //nolint:gosec // a path inside t.TempDir()
	require.NoError(t, readErr)
	assert.Equal(t, "old", string(data))
}

func TestStoreUpdated_isWhenTheSessionWasTakenNotWhenTheFileWasWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cookies.json")
	taken := time.Date(2026, time.December, 21, 12, 0, 0, 123000, time.UTC)
	require.NoError(t, ReplaceCookies(path, session("a"), taken))
	client, err := NewClient(path)
	require.NoError(t, err)
	require.NoError(t, client.SaveCookies(), "the client saves the unchanged cookies after each request")

	got, err := StoreUpdated(path)

	require.NoError(t, err)
	assert.True(t, got.Equal(taken), got)
}

func TestStoreUpdated_isZeroWithoutAUsableStore(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"damaged": "not json", "empty": "{}"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	for _, name := range []string{"missing", "damaged", "empty"} {
		got, err := StoreUpdated(filepath.Join(dir, name))
		require.NoError(t, err, name)
		assert.True(t, got.IsZero(), name)
	}
}

func TestSignedIn(t *testing.T) {
	assert.True(t, SignedIn(session("a")))
	assert.False(t, SignedIn(session("")))
	assert.False(t, SignedIn(nil))
}
