package cli

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/postalservice14/itemize-ynab/internal/adapters/chrome"
	"github.com/postalservice14/itemize-ynab/internal/adapters/walmart"
	"github.com/postalservice14/itemize-ynab/internal/infrastructure/config"
)

// walmartSite is the only site whose cookies are read from Chrome.
const walmartSite = "walmart.com"

// refreshFromChrome copies the Walmart session of the configured Chrome profile
// into the cookie store when it changed after the session in the store was
// taken. When Chrome cannot provide a session the run goes on with the existing
// store, and fails only if there is none. Which session a run uses is always
// logged, because a blocked run is hard to explain without it.
func refreshFromChrome(ctx context.Context, cfg config.Walmart, deps Deps, log *slog.Logger) error {
	if cfg.ChromeProfile == "" {
		log.Info("walmart.chrome_profile is not set; using the existing cookie store")
		return nil
	}
	storeTime, err := walmart.StoreUpdated(cfg.CookieFile)
	if err != nil {
		return fmt.Errorf("check the cookie store (setting walmart.cookie_file): %w", err)
	}
	cookies, updated, err := deps.ChromeCookies(ctx, cfg.ChromeProfile, storeTime)
	if err == nil && cookies == nil {
		log.Info("chrome has no newer walmart session; using the existing cookie store",
			"profile", cfg.ChromeProfile, "chrome_updated", updated, "store_updated", storeTime)
		return nil
	}
	if err == nil {
		// Chrome's own time, not now: a change Chrome had not saved to disk yet
		// must still count as newer on the next run.
		err = walmart.ReplaceCookies(cfg.CookieFile, cookies, updated)
	}
	switch {
	case err == nil:
		log.Info("walmart cookies refreshed from chrome", "profile", cfg.ChromeProfile, "chrome_updated", updated)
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

func readChromeCookies(ctx context.Context, profile string, newerThan time.Time) (map[string]string, time.Time, error) {
	reader, err := chrome.NewReader()
	if err != nil {
		return nil, time.Time{}, err
	}
	return reader.Cookies(ctx, profile, walmartSite, newerThan)
}
