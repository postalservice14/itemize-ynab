// Package chrome reads one site's cookies from a local Google Chrome profile on
// macOS, so a signed-in session can be reused without copying it by hand.
package chrome

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

const (
	cookieDBName = "Cookies"
	// chromeEpochOffsetMicros is 1601-01-01 to 1970-01-01, in microseconds:
	// Chrome counts from the former.
	chromeEpochOffsetMicros = 11_644_473_600_000_000
)

// errNoCookies marks a profile without cookies for the site.
var errNoCookies = errors.New("sign in there first")

// Reader reads cookies from the profiles under Dir.
type Reader struct {
	// Dir is Chrome's user data directory, which holds the profile directories.
	Dir string
	// Password returns Chrome's cookie encryption password.
	Password func(ctx context.Context) ([]byte, error)
	// Now is the clock, used to leave out expired cookies.
	Now func() time.Time
}

// NewReader returns a Reader for the current user's Chrome. Only macOS is
// supported.
func NewReader() (Reader, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Reader{}, fmt.Errorf("find the home directory: %w", err)
	}
	return newReader(runtime.GOOS, home)
}

func newReader(goos, home string) (Reader, error) {
	if goos != "darwin" {
		return Reader{}, errors.New("reading cookies from Chrome is only supported on macOS")
	}
	return Reader{
		Dir:      filepath.Join(home, "Library", "Application Support", "Google", "Chrome"),
		Password: keychainPassword,
		Now:      time.Now,
	}, nil
}

type cookie struct {
	host, name, value string
	encrypted         []byte
	updated           time.Time
}

// Cookies returns the unexpired cookies profile holds for site and its www
// host, by name, and when the newest of them last changed. The map is nil, and
// the password is not asked for, when none changed after newerThan. Errors never hold
// cookie values.
func (r Reader) Cookies(ctx context.Context, profile, site string, newerThan time.Time) (map[string]string, time.Time, error) {
	rows, err := r.load(ctx, profile, site)
	if err != nil {
		return nil, time.Time{}, err
	}
	if len(rows) == 0 {
		return nil, time.Time{}, fmt.Errorf("no %s cookies in Chrome profile %q: %w", site, profile, errNoCookies)
	}
	// load returns the most recently updated cookie first.
	updated := rows[0].updated
	if !updated.After(newerThan) {
		return nil, updated, nil
	}
	password, err := r.Password(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	key, err := deriveKey(password)
	if err != nil {
		return nil, time.Time{}, err
	}
	out := make(map[string]string, len(rows))
	for _, c := range rows {
		if _, ok := out[c.name]; ok {
			continue // an older cookie with the same name on the other host
		}
		if len(c.encrypted) > 0 {
			if c.value, err = decrypt(key, c.host, c.encrypted); err != nil {
				return nil, time.Time{}, fmt.Errorf("decrypt Chrome cookie %q: %w", c.name, err)
			}
		}
		out[c.name] = c.value
	}
	return out, updated, nil
}

func (r Reader) load(ctx context.Context, profile, site string) (_ []cookie, err error) {
	dir, err := os.MkdirTemp("", "itemize-ynab-chrome-") // created 0700
	if err != nil {
		return nil, fmt.Errorf("create a temporary directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	db, err := r.openCopy(profile, dir)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	return queryCookies(ctx, db, site, r.Now())
}

// openCopy opens a copy of the profile's cookie database in dir, because Chrome
// keeps the original locked while it runs. The journal files are copied too, so
// SQLite can recover a copy taken in the middle of a write.
func (r Reader) openCopy(profile, dir string) (*sql.DB, error) {
	src := filepath.Join(r.Dir, profile, cookieDBName)
	dst := filepath.Join(dir, cookieDBName)
	if err := copyFile(src, dst); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, r.unknownProfile(profile)
		}
		return nil, accessError(err)
	}
	for _, suffix := range []string{"-journal", "-wal"} {
		if err := copyFile(src+suffix, dst+suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("copy Chrome's cookie database journal: %w", err)
		}
	}
	db, err := sql.Open("sqlite", dst)
	if err != nil {
		return nil, fmt.Errorf("open Chrome's cookie database: %w", err)
	}
	return db, nil
}

// accessError explains a failed read of the cookie database. Since macOS 27 the
// system refuses other apps access to Chrome's own data.
func accessError(err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("macOS does not let this terminal read Chrome's data: replace walmart.chrome_profile with "+
			"`walmart.chrome_window: true`, or give the terminal Full Disk Access: %w", err)
	}
	return fmt.Errorf("copy Chrome's cookie database: %w", err)
}

func (r Reader) unknownProfile(profile string) error {
	matches, _ := filepath.Glob(filepath.Join(r.Dir, "*", cookieDBName)) // sorted; the pattern is valid
	names := make([]string, 0, len(matches))
	for _, m := range matches {
		names = append(names, fmt.Sprintf("%q", filepath.Base(filepath.Dir(m))))
	}
	found := "none"
	if len(names) > 0 {
		found = strings.Join(names, ", ")
	}
	return fmt.Errorf("no cookies for Chrome profile %q in %s; profiles with cookies: %s", profile, r.Dir, found)
}

// queryCookies reads the site's cookies, most recently updated first. Cookies
// for other paths, for embedding in other sites (partitioned) and expired ones
// would not be sent with a normal request, so they are left out.
func queryCookies(ctx context.Context, db *sql.DB, site string, now time.Time) (_ []cookie, err error) {
	rows, err := db.QueryContext(ctx, `
		SELECT host_key, name, value, encrypted_value, last_update_utc
		FROM cookies
		WHERE host_key IN (?, ?, ?, ?) AND path = '/' AND top_frame_site_key = ''
		  AND (expires_utc = 0 OR expires_utc > ?)
		ORDER BY last_update_utc DESC`,
		site, "."+site, "www."+site, ".www."+site, now.UnixMicro()+chromeEpochOffsetMicros)
	if err != nil {
		return nil, fmt.Errorf("read Chrome's cookie database: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	var out []cookie
	for rows.Next() {
		var c cookie
		var updated int64
		if err := rows.Scan(&c.host, &c.name, &c.value, &c.encrypted, &updated); err != nil {
			return nil, fmt.Errorf("read a Chrome cookie: %w", err)
		}
		c.updated = time.UnixMicro(updated - chromeEpochOffsetMicros)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read Chrome's cookie database: %w", err)
	}
	return out, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src) //nolint:gosec // a path in the user's own Chrome profile
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // inside our temporary directory
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
