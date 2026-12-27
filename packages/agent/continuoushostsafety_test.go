package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/patriceckhart/zot/packages/continuous"
)

func TestServeSafetyFlags(t *testing.T) {
	opts, err := parseContinuousServeArgs([]string{"--store", "s", "--token-fd", "3", "--approval-policy", "p.json", "--env-allow", "GO*", "--env-allow", "CI"})
	if err != nil || opts.tokenFD != 3 || opts.approvalPolicy != "p.json" || !opts.safeEnv || len(opts.envAllow) != 2 {
		t.Fatalf("%+v %v", opts, err)
	}
	for _, bad := range [][]string{
		{"--token-fd", "1"}, {"--token-fd", "x"}, {"--token-fd", "3", "--token-file", "f"},
		{"--env-allow", "*"}, {"--env-allow", "A=b"}, {"--approval-policy"},
	} {
		if _, err := parseContinuousServeArgs(append([]string{"--store", "s"}, bad...)); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

// inheritedPipe keeps the test's own handle reachable. Its finalizer would
// otherwise close the descriptor number a second time after serve closed it.
var inheritedPipe *os.File

// A host started the way a supervisor starts it: tokens over a pipe, an
// approval policy, and a restricted environment. The approved shell command
// must not see the provider key, and the read tool must refuse auth.json.
func TestContinuousServeSafeHost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses an inherited descriptor and a POSIX shell")
	}
	home := t.TempDir()
	t.Setenv("ZOT_HOME", home)
	// Calling serve directly skips Run's process markers.
	t.Setenv("ZOT_AGENT", "1")
	t.Setenv("OPENAI_API_KEY", "synthetic-key")
	auth := filepath.Join(home, "auth.json")
	if err := os.WriteFile(auth, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	readArgs, _ := json.Marshal(map[string]string{"path": auth})
	fake := &fakeChatServer{script: []string{
		toolChunk("c1", "read", string(readArgs)),
		toolChunk("c2", "bash", `{"command":"echo key=[$OPENAI_API_KEY] agent=[$ZOT_AGENT]"}`),
		textChunk("finished"),
	}}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()
	policy := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(policy, []byte(`{"tools":{"read":"allow"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sockDir, err := os.MkdirTemp("", "zs")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockDir)
	sock := filepath.Join(sockDir, "h.sock")
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	inheritedPipe = pr
	if _, err := pw.WriteString("admin-token-0123456789 admin\n"); err != nil {
		t.Fatal(err)
	}
	pw.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	served := make(chan error, 1)
	defer func() {
		cancel()
		<-served
	}()
	go func() {
		defer close(served)
		// The descriptor belongs to serve from here on.
		served <- runContinuousServe(ctx, []string{"--store", filepath.Join(t.TempDir(), "store"), "--durability", "process", "--socket", sock,
			"--token-fd", strconv.Itoa(int(pr.Fd())), "--approval-policy", policy, "--safe-env", "--provider", "openai", "--model", "gpt-4o-mini",
			"--base-url", srv.URL, "--cwd", t.TempDir(), "--no-ext", "--no-skills"}, os.Stderr)
	}()
	var client *continuous.Client
	for client == nil {
		select {
		case err := <-served:
			t.Fatalf("serve exited early: %v", err)
		case <-ctx.Done():
			t.Fatal("endpoint not created")
		case <-time.After(10 * time.Millisecond):
		}
		client, _ = continuous.Dial(ctx, sock, "admin-token-0123456789")
	}
	defer client.Close()
	var c continuous.Conversation
	if err := client.CallInto(ctx, "conversation.create", map[string]any{"workspace": "w"}, &c); err != nil {
		t.Fatal(err)
	}
	var sub continuous.Submission
	if err := client.CallInto(ctx, "conversation.submit", map[string]any{"id": c.ID, "content": "go"}, &sub); err != nil {
		t.Fatal(err)
	}
	var pending struct{ Approvals []continuous.Approval }
	for len(pending.Approvals) == 0 {
		if err := client.CallInto(ctx, "approval.list", map[string]any{"conversation": c.ID}, &pending); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(pending.Approvals) != 1 || pending.Approvals[0].Tool != "bash" {
		t.Fatalf("approvals: %+v", pending.Approvals)
	}
	if _, err := client.Call(ctx, "approval.decide", map[string]any{"id": pending.Approvals[0].ID, "allow": true}); err != nil {
		t.Fatal(err)
	}
	if err := client.CallInto(ctx, "submission.wait", map[string]any{"id": sub.ID}, &sub); err != nil || sub.State != "answered" {
		t.Fatalf("submission: %+v %v", sub, err)
	}
	raw, err := client.Call(ctx, "conversation.snapshot", map[string]any{"id": c.ID})
	if err != nil {
		t.Fatal(err)
	}
	transcript := string(raw)
	if !strings.Contains(transcript, "key=[] agent=[1]") || strings.Contains(transcript, "key=[synthetic") {
		t.Fatal("provider key reached the shell, or the shell did not run")
	}
	if !strings.Contains(transcript, "holds credentials or state of the zot host") {
		t.Fatal("read tool was not refused auth.json")
	}
	var stop struct{ Stopping bool }
	if err := client.CallInto(ctx, "runtime.shutdown", nil, &stop); err != nil || !stop.Stopping {
		t.Fatalf("shutdown: %+v %v", stop, err)
	}
	select {
	case err := <-served:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("host did not stop")
	}
}
