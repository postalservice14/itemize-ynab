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
