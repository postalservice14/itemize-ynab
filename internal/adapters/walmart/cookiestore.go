package walmart

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// requiredCookies are the cookies a signed-in session always has; the client's
// cURL importer requires the same three.
var requiredCookies = []string{"CID", "SPID", "auth"}

// cookieStoreFile mirrors the client's cookie store JSON. The client can only
// fill a store from a cURL capture, so a session from another source is written
// in its format. RequestProfile is passed through untouched.
type cookieStoreFile struct {
	Cookies        map[string]storedCookie `json:"cookies"`
	LastUpdate     time.Time               `json:"last_update"`
	RequestProfile json.RawMessage         `json:"request_profile,omitempty"`
}

type storedCookie struct {
	Value      string    `json:"value"`
	LastUpdate time.Time `json:"last_update"`
	Source     string    `json:"source"`
	Essential  bool      `json:"essential"`
}

// SignedIn reports whether cookies hold a signed-in Walmart session.
func SignedIn(cookies map[string]string) bool {
	for _, name := range requiredCookies {
		if cookies[name] == "" {
			return false
		}
	}
	return true
}

// StoreUpdated returns when the session in the store at path was taken, or zero
// without a usable store. The file's modification time cannot tell: the client
// saves the same cookies again after every request, and keeps the ones Walmart
// sends back in memory only.
func StoreUpdated(path string) (time.Time, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the operator's configured cookie store
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read the cookie store: %w", err)
	}
	var store cookieStoreFile
	if json.Unmarshal(data, &store) != nil || len(store.Cookies) == 0 {
		return time.Time{}, nil // nothing worth keeping
	}
	return store.LastUpdate, nil
}

// ReplaceCookies replaces every cookie in the store at path with cookies (name
// to value), last changed at updated, so none of an older session survive.
// The request headers and query hash saved by an earlier cURL import are kept. A session that is not signed in
// is an error and leaves the store alone. Errors never hold cookie values.
func ReplaceCookies(path string, cookies map[string]string, updated time.Time) error {
	out := cookieStoreFile{Cookies: make(map[string]storedCookie, len(cookies)), LastUpdate: updated}
	for name, value := range cookies {
		out.Cookies[name] = storedCookie{Value: value, LastUpdate: updated, Source: "chrome"}
	}
	for _, name := range requiredCookies {
		c := out.Cookies[name]
		if c.Value == "" {
			return fmt.Errorf("the session has no %s cookie: sign in at walmart.com", name)
		}
		c.Essential = true
		out.Cookies[name] = c
	}
	data, err := os.ReadFile(path) //nolint:gosec // the operator's configured cookie store
	switch {
	case err == nil:
		var old cookieStoreFile
		if json.Unmarshal(data, &old) == nil { // an unreadable store is simply replaced
			out.RequestProfile = old.RequestProfile
		}
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("read the cookie store: %w", err)
	}
	return writeStore(path, out)
}

// writeStore writes through an owner-only temporary file and a rename, so the
// store is never half written.
func writeStore(path string, store cookieStoreFile) error {
	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the cookie store: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create the cookie store's directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".cookies-*.tmp") // created 0600
	if err != nil {
		return fmt.Errorf("create a temporary cookie store: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // gone already after the rename
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return fmt.Errorf("write the cookie store: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("replace the cookie store: %w", err)
	}
	return nil
}
