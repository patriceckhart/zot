// Package childenv decides which environment variables shell tools,
// extensions, and MCP servers inherit. By default they inherit everything.
// A host that serves other clients can restrict them, so provider keys in
// the host environment do not reach commands an agent runs.
package childenv

import (
	"os"
	"runtime"
	"strings"
	"sync/atomic"
)

// base are the variables programs need to find their files, tools, and
// locale. None of them carries a credential. A trailing * matches a prefix.
var base = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "PWD", "TMPDIR", "TMP", "TEMP",
	"LANG", "LANGUAGE", "LC_*", "TZ", "TERM", "COLORTERM", "NO_COLOR",
	"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR",
	"AI_AGENT", "ZOT_AGENT", "ZOT_HOME",
	// Windows programs fail in unexpected ways without these.
	"SYSTEMROOT", "SYSTEMDRIVE", "WINDIR", "COMSPEC", "PATHEXT", "USERPROFILE", "USERNAME", "HOMEDRIVE", "HOMEPATH",
	"APPDATA", "LOCALAPPDATA", "PROGRAMDATA", "PROGRAMFILES", "PROGRAMFILES(X86)", "NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE",
}

var allowed atomic.Pointer[[]string]

// Restrict limits child processes started from now on to the base variables
// plus extra names. The setting is process-wide, like the environment itself.
// The returned function restores the previous setting.
func Restrict(extra []string) (restore func()) {
	names := append(append([]string(nil), base...), extra...)
	previous := allowed.Swap(&names)
	return func() { allowed.Store(previous) }
}

// Environ is os.Environ for a child process, filtered when restricted.
func Environ() []string {
	names := allowed.Load()
	if names == nil {
		return os.Environ()
	}
	return filter(os.Environ(), *names, runtime.GOOS == "windows")
}

func filter(env, names []string, foldCase bool) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		// Windows keeps per-drive directories in names starting with "=".
		cut := strings.IndexByte(kv[min(1, len(kv)):], '=')
		if cut < 0 {
			continue
		}
		name := kv[:cut+1]
		if foldCase {
			name = strings.ToUpper(name)
		}
		for _, pattern := range names {
			if foldCase {
				pattern = strings.ToUpper(pattern)
			}
			prefix, wildcard := strings.CutSuffix(pattern, "*")
			if name == pattern || (wildcard && prefix != "" && strings.HasPrefix(name, prefix)) {
				out = append(out, kv)
				break
			}
		}
	}
	return out
}
