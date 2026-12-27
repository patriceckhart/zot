package continuous

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/patriceckhart/zot/packages/provider"
)

func TestParseApprovalPolicy(t *testing.T) {
	p, err := ParseApprovalPolicy([]byte(`{"tools":{"read":"allow","bash":"ask"},"ttl_seconds":60}`))
	if err != nil {
		t.Fatal(err)
	}
	for tool, ask := range map[string]bool{"read": false, "bash": true, "mcp__new_tool": true, "": true} {
		if p.NeedsApproval("", tool, nil) != ask {
			t.Errorf("%q: needs approval = %v", tool, !ask)
		}
	}
	req, need := p.Approver("")(context.Background(), Conversation{}, provider.ToolCallBlock{Name: "bash"}, json.RawMessage(`{}`))
	if !need || req.TTL != time.Minute || req.Summary == "" {
		t.Fatalf("request: %+v %v", req, need)
	}
	// The zero value must not allow anything.
	if !(ApprovalPolicy{}).NeedsApproval("", "read", nil) {
		t.Fatal("zero policy allowed a tool")
	}
	for _, bad := range []string{
		``, `null`, `[]`, `{"default":"allow"} {}`, `{"default":"Allow"}`, `{"default":"deny"}`,
		`{"tools":{"bash":"alow"}}`, `{"tools":{"":"allow"}}`, `{"tools":{" bash":"ask"}}`,
		`{"tool":{"bash":"ask"}}`, `{"ttl_seconds":-1}`, `{"ttl_seconds":9223372036854775807}`,
	} {
		if _, err := ParseApprovalPolicy([]byte(bad)); err == nil || !strings.HasPrefix(err.Error(), "approval policy") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestWorkspaceVerdict(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := ParseApprovalPolicy([]byte(`{"tools":{"edit":"workspace"}}`))
	if err != nil {
		t.Fatal(err)
	}
	check := func(path string, ask bool) {
		t.Helper()
		args, _ := json.Marshal(map[string]string{"path": path})
		if got := p.NeedsApproval(root, "edit", args); got != ask {
			t.Errorf("%s: needs approval = %v", path, got)
		}
	}
	p.Default = PolicyWorkspace
	if !p.NeedsApproval(root, "bash", json.RawMessage(`{"command":"pwd"}`)) {
		t.Error("workspace default allowed a pathless command")
	}
	check("src/main.go", false)
	check("new/deep/file.go", false)
	check(filepath.Join(root, "src"), false)
	check("..notes", false)
	check("../x", true)
	check("src/../../x", true)
	check(filepath.Join(outside, "x"), true)
	check(".git/hooks/pre-commit", true)
	check("src/.GIT/config", true)
	if err := os.Symlink(outside, filepath.Join(root, "link")); err == nil {
		check("link/new.txt", true)
		if err := os.Symlink(filepath.Join(outside, "absent"), filepath.Join(root, "dangling")); err != nil {
			t.Fatal(err)
		}
		check("dangling", true)
	}
	for _, args := range []string{`{"path":1}`, `[]`, `{`, `{}`, `{"path":""}`, `null`} {
		if !p.NeedsApproval(root, "edit", json.RawMessage(args)) {
			t.Errorf("%s allowed", args)
		}
	}
	if !p.NeedsApproval("", "edit", nil) || !p.NeedsApproval(root, "edit", nil) {
		t.Error("an unknown root must ask, as must a missing path")
	}
}
