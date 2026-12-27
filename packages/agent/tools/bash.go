package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/patriceckhart/zot/internal/childenv"
	"github.com/patriceckhart/zot/packages/core"
	"github.com/patriceckhart/zot/packages/provider"
)

const (
	maxBashLines       = 2000
	maxBashBytes       = 50 * 1024
	maxScriptBashBytes = 1024 * 1024
)

// BashTool runs a shell command in the agent's cwd.
type BashTool struct {
	CWD     string
	Sandbox *Sandbox
	// StartupFile is an optional trusted Bash startup file. Empty disables loading.
	StartupFile string
	// Shell is an optional argv prefix. The command is appended as one argument.
	Shell []string
	// TimeoutSeconds is the default execution timeout. Zero means no default.
	TimeoutSeconds int
}

type bashArgs struct {
	Command string `json:"command"`
	Timeout int    `json:"timeout,omitempty"`
}

const bashSchema = `{"type":"object","properties":{"command":{"type":"string"},"timeout":{"type":"integer"}},"required":["command"]}`

func (t *BashTool) Name() string { return "bash" }
func (t *BashTool) Description() string {
	if len(t.Shell) > 0 {
		return fmt.Sprintf("Run a command via configured shell argv %q, with the command appended as the final argument. stdout+stderr merged.", t.Shell) + shellTimeoutDescription(t.TimeoutSeconds)
	}
	return shellDescription(currentShell()) + shellTimeoutDescription(t.TimeoutSeconds)
}
func (t *BashTool) Schema() json.RawMessage       { return json.RawMessage(bashSchema) }
func (t *BashTool) OutputSchema() json.RawMessage { return json.RawMessage(shellOutputSchema) }

const shellOutputSchema = `{"type":"object","properties":{"output":{"type":"string"},"truncated":{"type":"boolean"},"full_output_path":{"type":"string"},"exit_code":{"type":"integer"},"wall_time_seconds":{"type":"number"}},"required":["output","truncated","exit_code","wall_time_seconds"]}`

func (t *BashTool) Execute(ctx context.Context, raw json.RawMessage, progress func(string)) (core.ToolResult, error) {
	return executeShell(ctx, raw, progress, t.CWD, "$", t.TimeoutSeconds, func(command string) error {
		if err := t.Sandbox.CheckCommand(command); err != nil {
			return err
		}
		return t.Sandbox.CheckBashPermission(command)
	}, func(ctx context.Context, command string) (*exec.Cmd, error) {
		return t.newCommand(ctx, currentShell(), command)
	})
}

// executeShell shares output streaming, timeouts and result formatting across shells.
func executeShell(ctx context.Context, raw json.RawMessage, progress func(string), cwd, prompt string, timeoutSeconds int, check func(string) error, newCommand func(context.Context, string) (*exec.Cmd, error)) (core.ToolResult, error) {
	var a bashArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return core.ToolResult{}, fmt.Errorf("invalid args: %w", err)
	}
	if strings.TrimSpace(a.Command) == "" {
		return core.ToolResult{}, fmt.Errorf("command is required")
	}
	if err := check(a.Command); err != nil {
		return core.ToolResult{}, err
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}

	timeout, err := shellTimeout(timeoutSeconds, a.Timeout)
	if err != nil {
		return core.ToolResult{}, err
	}
	runCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	start := time.Now()
	cmd, err := newCommand(runCtx, a.Command)
	if err != nil {
		return core.ToolResult{}, err
	}
	cmd.Dir = cwd
	// Mark direct tool subprocesses separately from the zot process itself.
	// Descendants inherit this marker as usual.
	cmd.Env = append(childenv.Environ(), "ZOT_CHILD_SESSION=1")
	// Bound output draining if descendants retain handles after cancellation.
	cmd.WaitDelay = 2 * time.Second
	setProcessGroup(cmd)

	// Capture merged stdout+stderr with line-by-line streaming.
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		return core.ToolResult{}, fmt.Errorf("start: %w", err)
	}

	// Writer to both the buffer (trimmed) and progress callback.
	captured := &bytes.Buffer{}
	// Spill the complete stream, not just the bounded model-facing prefix.
	full, _ := os.CreateTemp("", "zot-bash-*.log")
	var fullPath string
	if full != nil {
		fullPath = full.Name()
		defer full.Close()
	}
	var outputBytes int64
	// Keep a circular tail independently of the spill so disk errors do not
	// turn the structured result into a prefix-only snapshot.
	tail := make([]byte, maxScriptBashBytes/2)
	tailEnd := 0
	done := make(chan struct{})

	// Watch for context cancellation and kill the entire process
	// group immediately. exec.CommandContext only kills the direct
	// process, but child processes (e.g. grep spawned by the shell)
	// keep the output pipe open and block cmd.Wait() indefinitely.
	go func() {
		select {
		case <-runCtx.Done():
			killProcessGroup(cmd)
			// Close the write end so the reader goroutine unblocks.
			pw.Close()
		case <-done:
		}
	}()
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, err := pr.Read(buf)
			if n > 0 {
				chunk := buf[:n]
				outputBytes += int64(n)
				copied := copy(tail[tailEnd:], chunk)
				tailEnd += copied
				if tailEnd == len(tail) {
					tailEnd = 0
				}
				if copied < n {
					tailEnd = copy(tail, chunk[copied:])
				}
				if full != nil {
					if _, writeErr := full.Write(chunk); writeErr != nil {
						full.Close()
						os.Remove(fullPath)
						full, fullPath = nil, ""
					}
				}
				if captured.Len() < maxScriptBashBytes {
					room := maxScriptBashBytes - captured.Len()
					if n > room {
						captured.Write(chunk[:room])
					} else {
						captured.Write(chunk)
					}
				}
				if progress != nil {
					progress(string(chunk))
				}
			}
			if err != nil {
				return
			}
		}
	}()

	waitErr := cmd.Wait()
	pw.Close()
	<-done

	if full != nil {
		if err := full.Close(); err != nil {
			os.Remove(fullPath)
			fullPath = ""
		}
	}
	scriptOutput := captured.String()
	scriptTruncated := outputBytes > int64(maxScriptBashBytes)
	output := scriptOutput
	if scriptTruncated {
		head := captured.Bytes()[:maxScriptBashBytes/2]
		last := append(append(make([]byte, 0, len(tail)), tail[tailEnd:]...), tail[:tailEnd]...)
		scriptOutput = shellUTF8Head(head) + fmt.Sprintf("\n\n[... %d bytes omitted ...]\n\n", outputBytes-int64(maxScriptBashBytes)) + shellUTF8Tail(last)
	}
	truncBytes := outputBytes > int64(maxBashBytes)
	if len(output) > maxBashBytes {
		output = output[:maxBashBytes]
	}
	lines := strings.Split(output, "\n")
	truncLines := false
	if len(lines) > maxBashLines {
		lines = lines[:maxBashLines]
		truncLines = true
	}
	trimmed := strings.Join(lines, "\n")

	exitCode := 0
	if waitErr != nil {
		if ee, ok := waitErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = -1
		}
	}

	elapsed := time.Since(start)

	// Terminal-log style: echo the command on the first line with
	// a shell-prompt prefix, a blank line, the captured output, and
	// a footer showing exit code + elapsed time. Matches the look
	// a human would see if they ran the command themselves, which
	// makes the model's reasoning about it more natural too.
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s %s\n", prompt, a.Command)
	if trimmed != "" {
		sb.WriteString("\n")
		sb.WriteString(trimmed)
		if !strings.HasSuffix(trimmed, "\n") {
			sb.WriteString("\n")
		}
	}
	if truncLines {
		fmt.Fprintf(&sb, "... [truncated at %d lines]\n", maxBashLines)
	}
	if truncBytes {
		fmt.Fprintf(&sb, "... [truncated at %d bytes]\n", maxBashBytes)
	}
	sb.WriteString("\n")
	if exitCode == 0 {
		fmt.Fprintf(&sb, "[exit 0]")
	} else {
		fmt.Fprintf(&sb, "[exit %d]", exitCode)
	}

	if truncBytes || truncLines {
		if fullPath != "" {
			fmt.Fprintf(&sb, " (full output: %s)", fullPath)
		}
	} else if fullPath != "" {
		os.Remove(fullPath)
		fullPath = ""
	}
	fmt.Fprintf(&sb, "  Took %s", humanDuration(elapsed))

	isErr := exitCode != 0 || runCtx.Err() != nil
	status := ""
	if runCtx.Err() == context.DeadlineExceeded {
		status = "timed_out"
		sb.WriteString("\nCommand timed out.")
	}
	if runCtx.Err() == context.Canceled {
		status = "cancelled"
	}
	structured := map[string]any{
		"output":            scriptOutput,
		"truncated":         scriptTruncated,
		"exit_code":         exitCode,
		"wall_time_seconds": elapsed.Seconds(),
	}
	if scriptTruncated && fullPath != "" {
		structured["full_output_path"] = fullPath
	}
	structuredJSON, _ := json.Marshal(structured)
	if runCtx.Err() != nil {
		structuredJSON = nil
	}
	return core.ToolResult{
		StructuredContent: structuredJSON,
		Status:            status,
		Content:           []provider.Content{provider.TextBlock{Text: sb.String()}},
		IsError:           isErr,
		Details: map[string]any{
			"exit_code":        exitCode,
			"full_output_path": fullPath,
			"lines_truncated":  truncLines,
			"bytes_truncated":  truncBytes,
			"duration_ms":      elapsed.Milliseconds(),
		},
	}, nil
}

// humanDuration renders a duration in the "Took X.Ys" style used by
// the shell-log output: tenths of a second for sub-minute runs,
// whole seconds once we pass a minute. Trailing zeros dropped so
// "0.1s" instead of "0.10s".
func humanDuration(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return "0.0s"
	case d < time.Minute:
		s := d.Seconds()
		return fmt.Sprintf("%.1fs", s)
	case d < time.Hour:
		m := int(d.Minutes())
		s := int(d.Seconds()) - m*60
		return fmt.Sprintf("%dm%ds", m, s)
	default:
		h := int(d.Hours())
		m := int(d.Minutes()) - h*60
		return fmt.Sprintf("%dh%dm", h, m)
	}
}

func writeFullOutput(s string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := filepath.Join(os.TempDir(), "zot-bash-"+hex.EncodeToString(b)+".log")
	if err := os.WriteFile(name, []byte(s), 0o600); err != nil {
		return ""
	}
	return name
}

type shellCommand struct {
	path   string
	flag   string
	isBash bool
}

func currentShell() shellCommand {
	return resolveShell(runtime.GOOS, isExecutableFile, exec.LookPath)
}

func resolveShell(goos string, executable func(string) bool, lookPath func(string) (string, error)) shellCommand {
	if goos == "windows" {
		return shellCommand{path: "cmd", flag: "/C"}
	}
	if executable("/bin/bash") {
		return shellCommand{path: "/bin/bash", flag: "-c", isBash: true}
	}
	if path, err := lookPath("bash"); err == nil {
		return shellCommand{path: path, flag: "-c", isBash: true}
	}
	return shellCommand{path: "/bin/sh", flag: "-c"}
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Mode().Perm()&0o111 != 0
}

func shellDescription(shell shellCommand) string {
	if shell.flag == "/C" {
		return "Run a Windows Command Prompt command via cmd /C (not bash: no grep/ls/cat/sed, no $VAR or single quotes; use findstr/dir/type/where and %VAR%). stdout+stderr merged."
	}
	if shell.isBash {
		return fmt.Sprintf("Run a Bash command via %s -c. stdout+stderr merged.", shell.path)
	}
	return "Bash is unavailable; run a POSIX sh command via /bin/sh -c. stdout+stderr merged."
}

// ValidateShell checks an optional argv prefix without requiring the executable
// to be installed on the machine where configuration is saved.
func ValidateShell(shell []string) error {
	if len(shell) > 0 && strings.TrimSpace(shell[0]) == "" {
		return fmt.Errorf("shell executable must not be empty")
	}
	for _, arg := range shell {
		if strings.ContainsRune(arg, 0) {
			return fmt.Errorf("shell arguments must not contain NUL")
		}
	}
	return nil
}

func (t *BashTool) newCommand(ctx context.Context, shell shellCommand, command string) (*exec.Cmd, error) {
	if err := ValidateShell(t.Shell); err != nil {
		return nil, err
	}
	if len(t.Shell) > 0 {
		// Only a direct Bash invocation can source a host startup file.
		// Never inject host paths into a wrapper or a remote command.
		base := strings.ToLower(filepath.Base(t.Shell[0]))
		shell = shellCommand{path: t.Shell[0]}
		if len(t.Shell) == 2 {
			shell.flag = t.Shell[1]
			shell.isBash = (base == "bash" || base == "bash.exe") && shell.flag == "-c"
		}
		if !shell.isBash {
			argv := append([]string(nil), t.Shell[1:]...)
			cmd := exec.CommandContext(ctx, t.Shell[0], append(argv, command)...)
			if base == "cmd" || base == "cmd.exe" {
				applyRawCmdLine(cmd, shell, command)
			}
			return cmd, nil
		}
	}
	if shell.isBash && t.StartupFile != "" {
		path, err := filepath.Abs(t.StartupFile)
		if err != nil {
			return nil, fmt.Errorf("bash startup path: %w", err)
		}
		info, err := os.Stat(path)
		switch {
		case os.IsNotExist(err):
			// A startup file is optional.
		case err != nil:
			return nil, fmt.Errorf("bash startup file: %w", err)
		case !info.Mode().IsRegular():
			return nil, fmt.Errorf("bash startup file %q is not a regular file", path)
		default:
			// Bash reads inherited BASH_ENV before this script. Separate lines
			// let aliases take effect before Bash parses the requested command.
			quoted := "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
			command = "shopt -s expand_aliases\nsource " + quoted + " || exit $?\n" + command
		}
	}
	cmd := exec.CommandContext(ctx, shell.path, shell.flag, command)
	applyRawCmdLine(cmd, shell, command)
	return cmd, nil
}
