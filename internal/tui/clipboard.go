package tui

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const nativeClipboardTimeout = 300 * time.Millisecond

// writeOSC52 emits an OSC 52 clipboard escape sequence to w.
// Works natively across Kitty, Ghostty, WezTerm, iTerm2, Alacritty, tmux, and SSH
// with zero external dependencies.
func writeOSC52(w io.Writer, text string) error {
	if w == nil {
		return errors.New("nil writer")
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	_, err := fmt.Fprintf(w, "\x1b]52;c;%s\x07", encoded)
	return err
}

// copyToClipboard copies text to the system clipboard using OSC 52 as the
// primary universal mechanism and best-effort native clipboard tools as a
// fallback/sync when available on PATH.
func copyToClipboard(text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("empty clipboard text")
	}
	oscErr := writeOSC52(os.Stdout, text)
	nativeErr := copyNativeClipboard(text)
	if oscErr == nil {
		return nil
	}
	if nativeErr == nil {
		return nil
	}
	return oscErr
}

// copyNativeClipboard performs a best-effort, short-timeout write to the
// platform's native clipboard utility when a display session is present.
func copyNativeClipboard(text string) error {
	type clipTool struct {
		name string
		args []string
	}
	var candidates []clipTool

	switch runtime.GOOS {
	case "darwin":
		candidates = append(candidates, clipTool{name: "pbcopy"})
	default:
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			candidates = append(candidates, clipTool{name: "wl-copy"})
		}
		if os.Getenv("DISPLAY") != "" {
			candidates = append(candidates,
				clipTool{name: "xclip", args: []string{"-selection", "clipboard"}},
				clipTool{name: "xsel", args: []string{"--clipboard", "--input"}},
			)
		}
	}

	var lastErr error
	for _, tool := range candidates {
		path, err := exec.LookPath(tool.name)
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), nativeClipboardTimeout)
		cmd := exec.CommandContext(ctx, path, tool.args...)
		cmd.Stdin = strings.NewReader(text)
		err = cmd.Run()
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("no native clipboard utility available")
}
