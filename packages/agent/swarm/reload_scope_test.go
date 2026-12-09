package swarm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeDetachedFixture persists one agent with a terminal event log, as a
// previous zot process would have left it.
func writeDetachedFixture(t *testing.T, root, id, sessionID string) {
	t.Helper()
	stateDir := filepath.Join(root, "agents", id)
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	m := agentMeta{
		ID:           id,
		Task:         "task " + id,
		Dir:          root,
		InboxPath:    filepath.Join(stateDir, "in.sock"),
		EventLogPath: filepath.Join(stateDir, "events.jsonl"),
		SessionPath:  filepath.Join(stateDir, "session.json"),
		SessionID:    sessionID,
	}
	mb, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "meta.json"), mb, 0o644); err != nil {
		t.Fatal(err)
	}
	log, err := OpenEventLog(m.EventLogPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = log.Append(NewEvent("assistant_message", map[string]any{
		"content": []any{map[string]any{"type": "text", "text": "answer from " + id}},
	}))
	_ = log.Append(NewEvent("agent_stopped", map[string]any{"reason": "shutdown"}))
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
}

func replayState(a *Agent) (tailPending bool, status Status, lines int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.needsTailReplay, a.status, len(a.transcript)
}

// TestReloadDefersReplayToActiveSession checks that Reload reads only
// meta.json, and that SetActiveSession replays event logs only for agents
// the dashboard shows: matching SessionID, or empty legacy SessionID.
func TestReloadDefersReplayToActiveSession(t *testing.T) {
	root := t.TempDir()
	writeDetachedFixture(t, root, "mine", "session-a")
	writeDetachedFixture(t, root, "other", "session-b")
	writeDetachedFixture(t, root, "legacy", "")

	f := New(Config{Root: root, RepoRoot: root})
	if loaded, errs := f.Reload(); loaded != 3 || len(errs) != 0 {
		t.Fatalf("reload loaded=%d errs=%v", loaded, errs)
	}
	for _, id := range []string{"mine", "other", "legacy"} {
		pending, status, lines := replayState(f.Get(id))
		if !pending || status != StatusDetached || lines != 0 {
			t.Fatalf("%s replayed during Reload: pending=%t status=%s lines=%d", id, pending, status, lines)
		}
	}

	f.SetActiveSession("session-a")
	for _, id := range []string{"mine", "legacy"} {
		pending, status, lines := replayState(f.Get(id))
		if pending || status != StatusDone || lines != 1 {
			t.Fatalf("%s not replayed for its session: pending=%t status=%s lines=%d", id, pending, status, lines)
		}
	}
	if pending, status, _ := replayState(f.Get("other")); !pending || status != StatusDetached {
		t.Fatalf("other session's log was replayed: pending=%t status=%s", pending, status)
	}

	got := f.SnapshotAll()
	if len(got) != 2 || got[0].LastAssistant == "" || got[1].LastAssistant == "" {
		t.Fatalf("dashboard snapshot: %+v", got)
	}

	// Switching sessions replays the newly visible agent.
	f.SetActiveSession("session-b")
	if pending, status, lines := replayState(f.Get("other")); pending || status != StatusDone || lines != 1 {
		t.Fatalf("other not replayed after session switch: pending=%t status=%s lines=%d", pending, status, lines)
	}
}

// TestDeferredReplayOnDemand checks that paths which bypass the session
// filter, such as resuming by explicit ID, still recover the log.
func TestDeferredReplayOnDemand(t *testing.T) {
	root := t.TempDir()
	writeDetachedFixture(t, root, "elsewhere", "session-b")
	f := New(Config{Root: root, RepoRoot: root})
	if loaded, errs := f.Reload(); loaded != 1 || len(errs) != 0 {
		t.Fatalf("reload loaded=%d errs=%v", loaded, errs)
	}
	f.SetActiveSession("session-a")
	a := f.Get("elsewhere")
	a.loadFullTranscript()
	if pending, status, lines := replayState(a); pending || status != StatusDone || lines != 1 {
		t.Fatalf("on-demand replay: pending=%t status=%s lines=%d", pending, status, lines)
	}
}

func TestFullReplayStatusDoesNotDependOnPriorTailReplay(t *testing.T) {
	root := t.TempDir()
	writeDetachedFixture(t, root, "large", "session-a")
	path := filepath.Join(root, "agents", "large", "events.jsonl")
	log, err := OpenEventLog(path)
	if err != nil {
		t.Fatal(err)
	}
	appendErr := log.Append(NewEvent("diagnostic", map[string]any{"text": strings.Repeat("x", detachedReplayBytes)}))
	closeErr := log.Close()
	if appendErr != nil || closeErr != nil {
		t.Fatalf("append=%v close=%v", appendErr, closeErr)
	}
	for _, tailFirst := range []bool{false, true} {
		f := New(Config{Root: root, RepoRoot: root})
		if loaded, errs := f.Reload(); loaded != 1 || len(errs) != 0 {
			t.Fatalf("reload loaded=%d errs=%v", loaded, errs)
		}
		if tailFirst {
			f.SetActiveSession("session-a")
			if got := f.Get("large").Status(); got != StatusDetached {
				t.Fatalf("tail status = %s, want detached", got)
			}
		}
		got := f.SnapshotAll()
		if len(got) != 1 || got[0].Status != StatusDone || got[0].Activity != "shutdown (offline)" {
			t.Fatalf("tailFirst=%t: full replay returned %+v", tailFirst, got)
		}
	}
}
