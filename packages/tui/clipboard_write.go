package tui

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// ClipboardCopySequence asks the terminal to copy text via OSC 52. Terminals
// may block this request, and the protocol provides no success acknowledgement.
func ClipboardCopySequence(text string) string {
	return "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x07"
}

// IsSSHSession reports whether the environment identifies an SSH session.
func IsSSHSession() bool {
	return os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != ""
}

// WriteTerminalClipboardText sends an OSC 52 request to the controlling terminal.
// A successful write does not mean the client's clipboard was updated.
func WriteTerminalClipboardText(ctx context.Context, text string) error {
	return writeTerminalClipboardText(ctx, text, func() (io.WriteCloser, error) {
		if runtime.GOOS == "windows" {
			return nil, fmt.Errorf("/dev/tty is not supported on Windows")
		}
		return os.OpenFile("/dev/tty", os.O_WRONLY, 0)
	})
}

func writeTerminalClipboardText(ctx context.Context, text string, openTTY func() (io.WriteCloser, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tty, err := openTTY()
	if err != nil {
		return fmt.Errorf("clipboard request needs a controlling terminal: %w", err)
	}
	defer tty.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	seq := ClipboardCopySequence(text)
	n, err := io.WriteString(tty, seq)
	if err == nil && n != len(seq) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return fmt.Errorf("send terminal clipboard request: %w", err)
	}
	return nil
}

// WriteClipboardText copies text using local clipboard clients.
func WriteClipboardText(ctx context.Context, text string) error {
	if IsSSHSession() {
		return fmt.Errorf("local clipboard unavailable over SSH")
	}
	var commands []clipboardTextCommand
	switch runtime.GOOS {
	case "darwin":
		commands = []clipboardTextCommand{{name: "/usr/bin/pbcopy"}}
	case "linux":
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			commands = append(commands, clipboardTextCommand{name: "wl-copy"})
		}
		if os.Getenv("DISPLAY") != "" {
			commands = append(commands,
				clipboardTextCommand{name: "xclip", args: []string{"-selection", "clipboard"}},
				clipboardTextCommand{name: "xsel", args: []string{"--clipboard", "--input"}})
		}
		if len(commands) == 0 {
			commands = []clipboardTextCommand{
				{name: "wl-copy"},
				{name: "xclip", args: []string{"-selection", "clipboard"}},
				{name: "xsel", args: []string{"--clipboard", "--input"}},
			}
		}
	case "windows":
		// Selected text travels on stdin, never in arguments or command source.
		script := "[Console]::InputEncoding = [System.Text.Encoding]::UTF8\nSet-Clipboard -Value ([Console]::In.ReadToEnd())"
		commands = []clipboardTextCommand{
			{name: "powershell.exe", args: []string{"-NoProfile", "-NonInteractive", "-Command", script}},
			{name: "pwsh.exe", args: []string{"-NoProfile", "-NonInteractive", "-Command", script}},
		}
	}
	return writeClipboardTextCommands(ctx, text, commands...)
}

func writeClipboardTextCommands(ctx context.Context, text string, commands ...clipboardTextCommand) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	found := false
	for _, candidate := range commands {
		if err := ctx.Err(); err != nil {
			return err
		}
		path, err := exec.LookPath(candidate.name)
		if err != nil {
			continue
		}
		found = true
		cmd := exec.CommandContext(ctx, path, candidate.args...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !found {
		return errClipboardCommandUnavailable
	}
	// Command output can contain clipboard text. Do not include it in errors.
	return fmt.Errorf("clipboard copy command failed")
}
