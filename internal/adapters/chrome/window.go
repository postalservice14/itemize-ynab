package chrome

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

const (
	windowProfile = "Default"
	// windowPassword is the fixed password Chrome uses under
	// --use-mock-keychain.
	windowPassword = "mock_password" //nolint:gosec // a constant in Chrome's source, not a secret

	windowPoll    = 2 * time.Second
	windowTimeout = 5 * time.Minute
	quitTimeout   = 15 * time.Second
)

// Window opens the user's Chrome on a data directory of its own and reads the
// session from there. Unlike the user's normal profile, that directory is not
// guarded by macOS and its cookies need no keychain access. The browser is an
// ordinary one the user signs in to by hand; it is not remote controlled.
type Window struct {
	// Dir is the window's own Chrome data directory.
	Dir string
	// Poll is how often the saved cookies are checked.
	Poll time.Duration
	// Timeout bounds the wait for a signed-in session.
	Timeout time.Duration
	// Now is the clock.
	Now func() time.Time

	start func(args []string) (process, error)
}

// process is a running Chrome.
type process interface {
	// done is closed when the process has exited.
	done() <-chan struct{}
	// quit closes the browser and waits until it has exited.
	quit()
}

// NewWindow returns a Window with its data in dir. Only macOS is supported.
func NewWindow(dir string) (Window, error) {
	const app = "Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	home, _ := os.UserHomeDir() // an unknown home only loses the second place to look
	return newWindow(runtime.GOOS, dir, []string{filepath.Join("/", app), filepath.Join(home, app)})
}

func newWindow(goos, dir string, binaries []string) (Window, error) {
	if goos != "darwin" {
		return Window{}, errors.New("opening a Chrome window for the session is only supported on macOS")
	}
	for _, bin := range binaries {
		if _, err := os.Stat(bin); err != nil {
			continue
		}
		return Window{Dir: dir, Poll: windowPoll, Timeout: windowTimeout, Now: time.Now,
			start: func(args []string) (process, error) { return startProcess(bin, args, quitTimeout) }}, nil
	}
	return Window{}, errors.New("the Google Chrome app was not found in the Applications folder")
}

// Cookies opens url in the window and returns site's cookies and when they last
// changed. The window closes by itself once Chrome has saved cookies from this
// visit that satisfy signedIn, or, with keepOpen, when the user quits it. Errors
// never hold cookie values.
func (w Window) Cookies(ctx context.Context, url, site string, signedIn func(map[string]string) bool, keepOpen bool) (map[string]string, time.Time, error) {
	if err := os.MkdirAll(w.Dir, 0o700); err != nil {
		return nil, time.Time{}, fmt.Errorf("create the Chrome window's directory: %w", err)
	}
	opened := w.Now()
	proc, err := w.start([]string{"--user-data-dir=" + w.Dir, "--use-mock-keychain", "--no-first-run", "--no-default-browser-check", url})
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("open Chrome: %w", err)
	}
	reader := Reader{Dir: w.Dir, Now: w.Now, Password: func(context.Context) ([]byte, error) { return []byte(windowPassword), nil }}
	ready := func() bool {
		if keepOpen {
			return false
		}
		// Most errors only mean that Chrome has not saved its first cookies yet, or
		// is writing them. One that cannot go away ends the wait, and the read
		// after Chrome has quit reports it.
		cookies, _, err := reader.Cookies(ctx, windowProfile, site, opened)
		return errors.Is(err, errDecrypt) || (err == nil && signedIn(cookies))
	}
	if err := w.wait(ctx, proc, ready, keepOpen); err != nil {
		return nil, time.Time{}, err
	}
	// Chrome saves everything when it quits, so this read is complete.
	cookies, updated, err := reader.Cookies(ctx, windowProfile, site, opened)
	switch {
	case errors.Is(err, errNoCookies) || (err == nil && cookies == nil):
		return nil, time.Time{}, errors.New("the Chrome window saved no new session; if it was already open, quit it (Cmd+Q) and try again")
	case err != nil:
		return nil, time.Time{}, err
	case !signedIn(cookies):
		return nil, time.Time{}, fmt.Errorf("not signed in to %s in the Chrome window", site)
	}
	return cookies, updated, nil
}

// wait returns once Chrome has exited: by itself, or closed here when ready,
// after the timeout, or when ctx is done (the only error).
func (w Window) wait(ctx context.Context, proc process, ready func() bool, keepOpen bool) error {
	tick := time.NewTicker(w.Poll)
	defer tick.Stop()
	var timeout <-chan time.Time // never fires while the user decides when to quit
	if !keepOpen {
		timer := time.NewTimer(w.Timeout)
		defer timer.Stop()
		timeout = timer.C
	}
	for {
		select {
		case <-proc.done():
			return nil
		case <-ctx.Done():
			proc.quit()
			return ctx.Err()
		case <-timeout:
			proc.quit()
			return nil
		case <-tick.C:
			if ready() {
				proc.quit()
				return nil
			}
		}
	}
}

type execProcess struct {
	cmd    *exec.Cmd
	exited chan struct{}
	grace  time.Duration
}

func startProcess(bin string, args []string, grace time.Duration) (*execProcess, error) {
	// Not tied to a context: killing Chrome would lose cookies it has not saved.
	cmd := exec.Command(bin, args...) //nolint:gosec,noctx // Chrome's fixed path and our own flags
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &execProcess{cmd: cmd, exited: make(chan struct{}), grace: grace}
	go func() {
		_ = cmd.Wait() // how Chrome exits says nothing about the session
		close(p.exited)
	}()
	return p, nil
}

func (p *execProcess) done() <-chan struct{} { return p.exited }

// quit interrupts Chrome, which then saves its state and exits, and kills it
// only if that takes too long.
func (p *execProcess) quit() {
	_ = p.cmd.Process.Signal(os.Interrupt)
	select {
	case <-p.exited:
	case <-time.After(p.grace):
		_ = p.cmd.Process.Kill()
		<-p.exited
	}
}
