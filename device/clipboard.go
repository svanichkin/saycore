package device

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"

	"golang.org/x/term"
)

const osc52MaxClipboardBytes = 4096

// clipboard is the app's own clipboard (SetClipboard): a phone's, which no
// command reaches.
var clipboard atomic.Pointer[func(string)]

// SetClipboard gives text to copy to the app (nil: the system's commands).
func SetClipboard(f func(text string)) {
	if f == nil {
		clipboard.Store(nil)
		return
	}
	clipboard.Store(&f)
}

// CopyToClipboard copies text via OSC-52 and falls back to common OS clipboard helpers.
func CopyToClipboard(text string) {
	if text == "" {
		return
	}
	if f := clipboard.Load(); f != nil {
		(*f)(text)
		return
	}
	_ = copyViaPlatformClipboard(text)
	copyViaOSC52(text)
}

func copyViaOSC52(text string) bool {
	if text == "" || !term.IsTerminal(int(os.Stdout.Fd())) {
		return false
	}

	payload := []byte(text)
	if len(payload) > osc52MaxClipboardBytes {
		payload = payload[:osc52MaxClipboardBytes]
	}
	encoded := base64.StdEncoding.EncodeToString(payload)

	fmt.Printf("\x1b]52;c;%s\x07", encoded)
	return true
}

func copyViaPlatformClipboard(text string) error {
	switch runtime.GOOS {
	case "darwin":
		return runClipboardCommand(text, "pbcopy")
	case "windows":
		return setClipboard(text)
	case "plan9":
		return os.WriteFile("/dev/snarf", []byte(text), 0)
	default:
		commands := [][]string{
			{"wl-copy"},
			{"xclip", "-selection", "clipboard"},
			{"xsel", "--clipboard", "--input"},
			{"termux-clipboard-set"},
		}
		for _, cmd := range commands {
			if err := runClipboardCommand(text, cmd[0], cmd[1:]...); err == nil {
				return nil
			}
		}
		return fmt.Errorf("no clipboard helper found")
	}
}

func runClipboardCommand(text, name string, args ...string) error {
	if _, err := exec.LookPath(name); err != nil {
		return err
	}
	return runClipboardCommandWithArgs(text, name, args...)
}

func runClipboardCommandWithArgs(text, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin = strings.NewReader(text)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run()
}
