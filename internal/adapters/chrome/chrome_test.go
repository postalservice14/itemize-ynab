package chrome

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testPassword = "keychain-password-FAKE"
	secretValue  = "cookie-SECRET-value"
)

var testNow = time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)

type row struct {
	host, name, value string
	path, partition   string
	expires, updated  time.Time
	plain, noHash     bool
	password          string // testPassword when empty
	scheme            string // v10 when empty
}

func encrypt(t *testing.T, scheme, password string, plain []byte) []byte {
	t.Helper()
	key, err := deriveKey([]byte(password), schemeSalts[scheme])
	require.NoError(t, err)
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	data := append(bytes.Clone(plain), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(block, bytes.Repeat([]byte(" "), aes.BlockSize)).CryptBlocks(data, data)
	return append([]byte(scheme), data...)
}

// writeProfile builds a Chrome-shaped cookie database.
func writeProfile(t *testing.T, dir, profile string, rows ...row) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, profile), 0o700))
	db, err := sql.Open("sqlite", filepath.Join(dir, profile, "Cookies"))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	ctx := context.Background()
	_, err = db.ExecContext(ctx, `CREATE TABLE cookies (host_key TEXT, top_frame_site_key TEXT, name TEXT,
		value TEXT, encrypted_value BLOB, path TEXT, expires_utc INTEGER, last_update_utc INTEGER)`)
	require.NoError(t, err)
	for _, r := range rows {
		if r.path == "" {
			r.path = "/"
		}
		if r.updated.IsZero() {
			r.updated = testNow.Add(-time.Hour)
		}
		var expires int64
		if !r.expires.IsZero() {
			expires = toChromeTime(r.expires)
		}
		plain, enc := "", []byte{}
		if r.plain {
			plain = r.value
		} else {
			body := []byte(r.value)
			if !r.noHash {
				sum := sha256.Sum256([]byte(r.host))
				body = append(sum[:], body...)
			}
			password := r.password
			if password == "" {
				password = testPassword
			}
			scheme := r.scheme
			if scheme == "" {
				scheme = "v10"
			}
			enc = encrypt(t, scheme, password, body)
		}
		_, err = db.ExecContext(ctx, `INSERT INTO cookies VALUES (?,?,?,?,?,?,?,?)`,
			r.host, r.partition, r.name, plain, enc, r.path, expires, toChromeTime(r.updated))
		require.NoError(t, err)
	}
}

func toChromeTime(tm time.Time) int64 { return tm.UnixMicro() + chromeEpochOffsetMicros }

func reader(dir string) Reader {
	return Reader{Dir: dir, Now: func() time.Time { return testNow },
		Password: func(context.Context) ([]byte, error) { return []byte(testPassword), nil }}
}

func TestCookies_decryptsTheSitesLiveCookies(t *testing.T) {
	dir := t.TempDir()
	writeProfile(t, dir, "Default",
		row{host: ".walmart.com", name: "auth", value: secretValue},
		row{host: "www.walmart.com", name: "CID", value: "cid", noHash: true},
		row{host: ".walmart.com", name: "plain", value: "p", plain: true},
		row{host: ".walmart.com", name: "live", value: "l", expires: testNow.Add(time.Hour)},
		row{host: ".walmart.com", name: "expired", value: "x", expires: testNow.Add(-time.Hour)},
		row{host: ".walmart.com", name: "other-path", value: "x", path: "/account"},
		row{host: ".walmart.com", name: "partitioned", value: "x", partition: "https://example.com"},
		row{host: "photos.walmart.com", name: "subdomain", value: "x"},
		row{host: ".notwalmart.com", name: "lookalike", value: "x"},
	)

	got, updated, err := reader(dir).Cookies(context.Background(), "Default", "walmart.com", time.Time{})

	require.NoError(t, err)
	assert.True(t, updated.Equal(testNow.Add(-time.Hour)), "the newest change, not the time of reading")
	assert.Equal(t, map[string]string{"auth": secretValue, "CID": "cid", "plain": "p", "live": "l"}, got)
}

func TestCookies_newestOfTwoCookiesWithOneNameWins(t *testing.T) {
	dir := t.TempDir()
	writeProfile(t, dir, "Default",
		row{host: "www.walmart.com", name: "auth", value: "new", updated: testNow.Add(-time.Minute)},
		row{host: ".walmart.com", name: "auth", value: "old", updated: testNow.Add(-time.Hour)},
	)

	got, _, err := reader(dir).Cookies(context.Background(), "Default", "walmart.com", time.Time{})

	require.NoError(t, err)
	assert.Equal(t, "new", got["auth"])
}

func TestCookies_notNewerNeverAsksForThePassword(t *testing.T) {
	dir := t.TempDir()
	writeProfile(t, dir, "Default", row{host: ".walmart.com", name: "auth", value: "v", updated: testNow.Add(-time.Hour)})
	r := reader(dir)
	r.Password = func(context.Context) ([]byte, error) {
		t.Error("the keychain must not be read")
		return nil, nil
	}

	got, updated, err := r.Cookies(context.Background(), "Default", "walmart.com", testNow.Add(-time.Hour))

	require.NoError(t, err)
	assert.True(t, updated.Equal(testNow.Add(-time.Hour)))
	assert.Nil(t, got)
}

func TestCookies_readsWhileChromeHoldsTheDatabase(t *testing.T) {
	dir := t.TempDir()
	writeProfile(t, dir, "Default", row{host: ".walmart.com", name: "auth", value: "v"})
	db, err := sql.Open("sqlite", filepath.Join(dir, "Default", "Cookies"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = conn.ExecContext(context.Background(), "BEGIN EXCLUSIVE")
	require.NoError(t, err)

	got, _, err := reader(dir).Cookies(context.Background(), "Default", "walmart.com", time.Time{})

	require.NoError(t, err)
	assert.Equal(t, "v", got["auth"])
}

func TestCookies_errors(t *testing.T) {
	dir := t.TempDir()
	writeProfile(t, dir, "Default", row{host: ".example.com", name: "a", value: "b"})
	writeProfile(t, dir, "Profile 1", row{host: ".walmart.com", name: "auth", value: secretValue})
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "Crashpad"), 0o700))
	denied := func(context.Context) ([]byte, error) { return nil, errors.New("denied") }
	wrong := func(context.Context) ([]byte, error) { return []byte("wrong"), nil }

	tests := map[string]struct {
		profile  string
		password func(context.Context) ([]byte, error)
		want     string
	}{
		"unknown profile lists the real ones": {"Work", nil, `profiles with cookies: "Default", "Profile 1"`},
		"never visited the site":              {"Default", nil, "no walmart.com cookies"},
		"keychain refused":                    {"Profile 1", denied, "denied"},
		"wrong key":                           {"Profile 1", wrong, "decrypt"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			r := reader(dir)
			if tc.password != nil {
				r.Password = tc.password
			}

			got, _, err := r.Cookies(context.Background(), tc.profile, "walmart.com", time.Time{})

			require.ErrorContains(t, err, tc.want)
			assert.Nil(t, got)
			assert.NotContains(t, err.Error(), secretValue)
		})
	}
}

func TestDecrypt_rejectsMalformedValues(t *testing.T) {
	for name, enc := range map[string][]byte{
		"unknown scheme": []byte("v20aaaaaaaaaaaaaaaa"),
		"empty":          []byte("v10"),
		"partial block":  []byte("v10abc"),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := newDecrypter([]byte(testPassword)).decrypt(".walmart.com", enc)
			assert.Error(t, err)
		})
	}
}

func TestNewReader_onlyOnMacOS(t *testing.T) {
	r, err := newReader("darwin", "/Users/x")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("/Users/x", "Library", "Application Support", "Google", "Chrome"), r.Dir)

	_, err = newReader("linux", "/home/x")
	assert.ErrorContains(t, err, "macOS")
}

func TestCookies_macOSRefusalSaysWhatToDo(t *testing.T) {
	err := accessError(&os.PathError{Op: "open", Path: "Cookies", Err: os.ErrPermission})

	require.ErrorIs(t, err, os.ErrPermission)
	assert.ErrorContains(t, err, "walmart.chrome_window")
	assert.ErrorContains(t, err, "Full Disk Access")
}

func TestDecrypt_separateDataDirectoryScheme(t *testing.T) {
	// Made with Python's hashlib and openssl, following Chrome's source.
	enc, err := hex.DecodeString("76313116dcfab7684fb9864e396d2c41a13f7d20c763b10789e2a3555d8562fd948ff1eeb9773288d1211025a49abfd5110f2d")
	require.NoError(t, err)

	got, err := newDecrypter([]byte("mock_password")).decrypt(".walmart.com", enc)

	require.NoError(t, err)
	assert.Equal(t, "chocolate", got)
}
