package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"github.com/postalservice14/itemize-ynab/internal/adapters/chrome"
	"github.com/postalservice14/itemize-ynab/internal/adapters/walmart"
	"github.com/postalservice14/itemize-ynab/internal/infrastructure/config"
)

// walmartSite is the only site whose cookies are read from Chrome.
const walmartSite = "walmart.com"

// refreshFromChrome copies the Walmart session of the configured Chrome profile
// into the cookie store when Chrome's is the newer of the two. Runs rewrite the
// store as Walmart rotates cookies, so an older Chrome session must not replace
// it. When Chrome cannot provide a session the run goes on with the existing
// store, and fails only if there is none.
func refreshFromChrome(ctx context.Context, cfg config.Walmart, deps Deps, log *slog.Logger) error {
	if cfg.ChromeProfile == "" {
		return nil
	}
	var storeTime time.Time // zero without a store: any Chrome session is newer
	info, err := os.Stat(cfg.CookieFile)
	switch {
	case err == nil:
		storeTime = info.ModTime()
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("check the cookie store (setting walmart.cookie_file): %w", err)
	}

	cookies, newer, err := deps.ChromeCookies(ctx, cfg.ChromeProfile, storeTime)
	if err == nil && !newer {
		log.Debug("chrome has no newer walmart session; keeping the cookie store")
		return nil
	}
	if err == nil {
		err = walmart.ReplaceCookies(cfg.CookieFile, cookies, deps.Now())
	}
	switch {
	case err == nil:
		log.Info("walmart cookies refreshed from chrome", "profile", cfg.ChromeProfile)
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case storeTime.IsZero():
		return fmt.Errorf("read the Walmart session from Chrome (setting walmart.chrome_profile): %w", err)
	default:
		log.Warn("could not refresh walmart cookies from chrome; using the existing cookie store", "error", err)
		return nil
	}
}

func readChromeCookies(ctx context.Context, profile string, newerThan time.Time) (map[string]string, bool, error) {
	reader, err := chrome.NewReader()
	if err != nil {
		return nil, false, err
	}
	return reader.Cookies(ctx, profile, walmartSite, newerThan)
}
