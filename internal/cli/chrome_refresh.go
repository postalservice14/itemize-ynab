package cli

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/postalservice14/itemize-ynab/internal/adapters/chrome"
	"github.com/postalservice14/itemize-ynab/internal/adapters/walmart"
	"github.com/postalservice14/itemize-ynab/internal/infrastructure/config"
)

// walmartSite is the only site whose cookies are read from Chrome.
const walmartSite = "walmart.com"

const (
	ordersURL = "https://www.walmart.com/orders"
	// windowDirName is the Chrome window's data directory, next to the cookie store.
	windowDirName = "chrome-window"
)

// refreshFromChrome brings the cookie store up to date from Chrome, in the way
// the config asks for. A failure stops the run: going on with a stale session
// only gets the run blocked by Walmart, and hides the real problem. Which
// session a run uses is always logged.
func refreshFromChrome(ctx context.Context, cfg config.Walmart, deps Deps, log *slog.Logger) error {
	switch {
	case cfg.ChromeWindow:
		log.Info("opening a Chrome window to refresh the walmart session; it closes by itself in about a minute, " +
			"or once you have signed in if it asks")
		return refreshFromWindow(ctx, cfg.CookieFile, deps, false)
	case cfg.ChromeProfile != "":
		return refreshFromProfile(ctx, cfg, deps, log)
	default:
		log.Info("neither walmart.chrome_window nor walmart.chrome_profile is set; using the existing cookie store")
		return nil
	}
}

// refreshFromProfile copies the session of the user's normal Chrome profile when
// it changed after the session in the store was taken.
func refreshFromProfile(ctx context.Context, cfg config.Walmart, deps Deps, log *slog.Logger) error {
	storeTime, err := walmart.StoreUpdated(cfg.CookieFile)
	if err != nil {
		return fmt.Errorf("check the cookie store (setting walmart.cookie_file): %w", err)
	}
	cookies, updated, err := deps.ChromeCookies(ctx, cfg.ChromeProfile, storeTime)
	if err != nil {
		return fmt.Errorf("read the Walmart session from Chrome (setting walmart.chrome_profile): %w", err)
	}
	if cookies == nil {
		log.Info("chrome has no newer walmart session; using the existing cookie store",
			"profile", cfg.ChromeProfile, "chrome_updated", updated, "store_updated", storeTime)
		return nil
	}
	// Chrome's own time, not now: a change Chrome had not saved to disk yet must
	// still count as newer on the next run.
	if err := walmart.ReplaceCookies(cfg.CookieFile, cookies, updated); err != nil {
		return fmt.Errorf("store the Walmart session from Chrome: %w", err)
	}
	log.Info("walmart cookies refreshed from chrome", "profile", cfg.ChromeProfile, "chrome_updated", updated)
	return nil
}

func refreshFromWindow(ctx context.Context, cookieFile string, deps Deps, keepOpen bool) error {
	cookies, updated, err := deps.ChromeWindow(ctx, filepath.Join(filepath.Dir(cookieFile), windowDirName), keepOpen)
	if err != nil {
		return fmt.Errorf("get the Walmart session from the Chrome window: %w", err)
	}
	if err := walmart.ReplaceCookies(cookieFile, cookies, updated); err != nil {
		return fmt.Errorf("store the Walmart session from Chrome: %w", err)
	}
	return nil
}

// runWalmartLogin opens the tool's Chrome window until the user quits it, to
// sign in or to answer a challenge, and stores the session. Like import-curl it
// needs only the walmart section of the config.
func runWalmartLogin(ctx context.Context, configPath string, env Env) error {
	cookieFile, err := config.LoadCookieFile(configPath)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(env.Stdout, "Sign in to Walmart in the Chrome window that opens, then quit that Chrome (Cmd+Q).")
	if err := refreshFromWindow(ctx, cookieFile, env.Deps.withDefaults(), true); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(env.Stdout, "cookie store written to %s\n", cookieFile)
	return nil
}

func openChromeWindow(ctx context.Context, dir string, keepOpen bool) (map[string]string, time.Time, error) {
	window, err := chrome.NewWindow(dir)
	if err != nil {
		return nil, time.Time{}, err
	}
	return window.Cookies(ctx, ordersURL, walmartSite, walmart.SignedIn, keepOpen)
}

func readChromeCookies(ctx context.Context, profile string, newerThan time.Time) (map[string]string, time.Time, error) {
	reader, err := chrome.NewReader()
	if err != nil {
		return nil, time.Time{}, err
	}
	return reader.Cookies(ctx, profile, walmartSite, newerThan)
}
