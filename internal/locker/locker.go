// Package locker locks the active desktop session using platform-native
// commands (or a user-configured command) without requiring CGO.
package locker

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// ErrNoLocker is returned when no screen-lock command is available on PATH.
var ErrNoLocker = errors.New("piv-lock: no screen-lock command found (set --command)")

// Locker triggers a desktop session lock.
type Locker struct {
	args []string
	desc string
}

// Resolve returns a Locker using customCmd if non-empty, or auto-detects the
// first available platform screen-lock command.
func Resolve(customCmd string) (*Locker, error) {
	if s := strings.TrimSpace(customCmd); s != "" {
		if runtime.GOOS == "windows" {
			return &Locker{args: []string{"cmd", "/C", s}, desc: s}, nil
		}
		return &Locker{args: []string{"sh", "-c", s}, desc: s}, nil
	}

	var candidates [][]string
	switch runtime.GOOS {
	case "linux":
		candidates = [][]string{
			{"loginctl", "lock-session"},
			{"gdbus", "call", "--session", "--dest", "org.gnome.ScreenSaver", "--object-path", "/org/gnome/ScreenSaver", "--method", "org.gnome.ScreenSaver.Lock"},
			{"xdg-screensaver", "lock"},
		}
	case "darwin":
		candidates = [][]string{
			{"pmset", "displaysleepnow"},
		}
	case "windows":
		candidates = [][]string{
			{"rundll32.exe", "user32.dll,LockWorkStation"},
		}
	}

	for _, c := range candidates {
		if path, err := exec.LookPath(c[0]); err == nil {
			resolved := append([]string{path}, c[1:]...)
			return &Locker{args: resolved, desc: strings.Join(c, " ")}, nil
		}
	}
	return nil, ErrNoLocker
}

// String returns a human-readable description of the lock command.
func (l *Locker) String() string { return l.desc }

// Lock executes the configured screen-lock command.
func (l *Locker) Lock(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, l.args[0], l.args[1:]...) //nolint:gosec // user-configured or platform lock command
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("lock command failed: %w: %s", err, msg)
		}
		return fmt.Errorf("lock command failed: %w", err)
	}
	return nil
}

// Notify sends a best-effort desktop notification (currently notify-send on Linux).
func Notify(ctx context.Context, title, body string) {
	if runtime.GOOS != "linux" {
		return
	}
	path, err := exec.LookPath("notify-send")
	if err != nil {
		return
	}
	_ = exec.CommandContext(ctx, path, "-a", "piv-lock", "-i", "dialog-password", title, body).Run() //nolint:gosec // fixed binary
}
