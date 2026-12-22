package chrome

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeProcess is a Chrome that exits when asked to quit.
type fakeProcess struct {
	exited chan struct{}
	quits  int
}

func (p *fakeProcess) done() <-chan struct{} { return p.exited }

func (p *fakeProcess) quit() {
	p.quits++
	select {
	case <-p.exited:
	default:
		close(p.exited)
	}
}

func signedIn(c map[string]string) bool { return c["auth"] != "" }

// window returns a Window whose Chrome runs visit when it is opened.
func window(t *testing.T, visit func(dir string, p *fakeProcess)) (Window, *fakeProcess) {
	t.Helper()
	p := &fakeProcess{exited: make(chan struct{})}
	w := Window{Dir: t.TempDir(), Poll: time.Millisecond, Timeout: time.Second, Now: func() time.Time { return testNow }}
	w.start = func(args []string) (process, error) {
		assert.Contains(t, args, "--user-data-dir="+w.Dir)
		assert.Contains(t, args, "--use-mock-keychain")
		assert.Equal(t, "https://www.walmart.com/orders", args[len(args)-1])
		visit(w.Dir, p)
		return p, nil
	}
	return w, p
}

func (w Window) capture(keepOpen bool) (map[string]string, time.Time, error) {
	return w.Cookies(context.Background(), "https://www.walmart.com/orders", "walmart.com", signedIn, keepOpen)
}

func freshAuth() row {
	return row{host: ".walmart.com", name: "auth", value: secretValue, updated: testNow.Add(time.Second), password: windowPassword, scheme: "v11"}
}

func TestWindow_closesItselfOnceTheSessionIsFresh(t *testing.T) {
	w, p := window(t, func(dir string, _ *fakeProcess) { writeProfile(t, dir, "Default", freshAuth()) })

	got, updated, err := w.capture(false)

	require.NoError(t, err)
	assert.Equal(t, map[string]string{"auth": secretValue}, got)
	assert.True(t, updated.Equal(testNow.Add(time.Second)))
	assert.Equal(t, 1, p.quits)
}

func TestWindow_keepOpenWaitsForTheUserToQuit(t *testing.T) {
	w, p := window(t, func(dir string, p *fakeProcess) {
		writeProfile(t, dir, "Default", freshAuth())
		time.AfterFunc(30*time.Millisecond, func() { close(p.exited) })
	})
	w.Timeout = time.Millisecond // must not apply

	got, _, err := w.capture(true)

	require.NoError(t, err)
	assert.Equal(t, secretValue, got["auth"])
	assert.LessOrEqual(t, p.quits, 1)
}

func TestWindow_errors(t *testing.T) {
	stale := freshAuth()
	stale.updated = testNow.Add(-time.Hour)
	guest := freshAuth()
	guest.name = "guest"
	exit := func(p *fakeProcess) { close(p.exited) }
	stay := func(*fakeProcess) {}
	tests := map[string]struct {
		rows []row
		then func(*fakeProcess)
		want string
	}{
		"never signs in":                 {[]row{guest}, stay, "not signed in"},
		"closed before signing in":       {[]row{guest}, exit, "not signed in"},
		"already open in another window": {[]row{stale}, exit, "already open"},
		"nothing visited":                {nil, exit, "already open"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			w, p := window(t, func(dir string, p *fakeProcess) {
				writeProfile(t, dir, "Default", tc.rows...)
				tc.then(p)
			})
			w.Timeout = 20 * time.Millisecond

			got, _, err := w.capture(false)

			require.ErrorContains(t, err, tc.want)
			assert.Nil(t, got)
			assert.LessOrEqual(t, p.quits, 1)
		})
	}
}

func TestWindow_cancelClosesChrome(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	w, p := window(t, func(string, *fakeProcess) { cancel() })

	_, _, err := w.Cookies(ctx, "https://www.walmart.com/orders", "walmart.com", signedIn, true)

	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, p.quits)
}

func TestExecProcess_quitsGracefullyThenByForce(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("needs sh")
	}
	for name, script := range map[string]string{
		"graceful": "trap 'exit 0' INT; while :; do sleep 0.01; done",
		"stuck":    "trap '' INT; while :; do sleep 0.01; done",
	} {
		t.Run(name, func(t *testing.T) {
			p, err := startProcess(sh, []string{"-c", script}, 200*time.Millisecond)
			require.NoError(t, err)
			time.Sleep(50 * time.Millisecond)

			p.quit()

			select {
			case <-p.done():
			default:
				t.Fatal("quit returned before the process exited")
			}
		})
	}
}

func TestNewWindow_onlyOnMacOSWithChromeInstalled(t *testing.T) {
	_, err := newWindow("linux", "/p", nil)
	require.ErrorContains(t, err, "macOS")

	_, err = newWindow("darwin", "/p", []string{filepath.Join(t.TempDir(), "missing")})
	assert.ErrorContains(t, err, "not found")
}

func TestWindow_unreadableCookiesFailAtOnce(t *testing.T) {
	unreadable := freshAuth()
	unreadable.password = "another password"
	w, p := window(t, func(dir string, _ *fakeProcess) { writeProfile(t, dir, "Default", unreadable) })
	w.Timeout = time.Minute

	start := time.Now()
	_, _, err := w.capture(false)

	require.ErrorContains(t, err, "decrypt")
	assert.NotContains(t, err.Error(), secretValue)
	assert.Less(t, time.Since(start), 30*time.Second)
	assert.Equal(t, 1, p.quits)
}
