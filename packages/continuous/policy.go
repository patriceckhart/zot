package continuous

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/patriceckhart/zot/packages/provider"
)

// Verdicts of an ApprovalPolicy.
const (
	PolicyAllow = "allow"
	PolicyAsk   = "ask"
	// PolicyWorkspace allows a call whose "path" argument stays inside the
	// host's working directory and asks for any other. It fits the file
	// tools. For tools that reach files in other ways it promises nothing.
	PolicyWorkspace = "workspace"
)

// ApprovalPolicy decides which tool calls of a host need a persisted human
// decision. It is host configuration: clients can read it in runtime.status
// but cannot change it. A tool without a rule uses Default, which itself
// defaults to ask.
type ApprovalPolicy struct {
	Default string            `json:"default"`
	Tools   map[string]string `json:"tools,omitempty"`
	// TTLSeconds bounds how long a request stays decidable. Zero means no
	// expiry. An expired request is asked again, never allowed.
	TTLSeconds int64 `json:"ttl_seconds,omitempty"`
}

const maxApprovalTTLSeconds = int64((1<<63 - 1) / time.Second)

// ParseApprovalPolicy reads a policy document strictly: unknown fields,
// unknown verdicts, and trailing data are errors, so a typo cannot silently
// weaken the policy.
func ParseApprovalPolicy(data []byte) (ApprovalPolicy, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p *ApprovalPolicy
	if err := dec.Decode(&p); err != nil {
		return ApprovalPolicy{}, fmt.Errorf("approval policy: %w", err)
	}
	if p == nil {
		return ApprovalPolicy{}, fmt.Errorf("approval policy: expected an object")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return ApprovalPolicy{}, fmt.Errorf("approval policy: unexpected data after the policy object")
	}
	if p.Default == "" {
		p.Default = PolicyAsk
	}
	if !validVerdict(p.Default) {
		return ApprovalPolicy{}, fmt.Errorf("approval policy: default must be allow, ask, or workspace")
	}
	for name, verdict := range p.Tools {
		if strings.TrimSpace(name) == "" || name != strings.TrimSpace(name) {
			return ApprovalPolicy{}, fmt.Errorf("approval policy: invalid tool name %q", name)
		}
		if !validVerdict(verdict) {
			return ApprovalPolicy{}, fmt.Errorf("approval policy: tool %q must be allow, ask, or workspace", name)
		}
	}
	if p.TTLSeconds < 0 || p.TTLSeconds > maxApprovalTTLSeconds {
		return ApprovalPolicy{}, fmt.Errorf("approval policy: ttl_seconds is out of range")
	}
	return *p, nil
}

func validVerdict(v string) bool {
	return v == PolicyAllow || v == PolicyAsk || v == PolicyWorkspace
}

// NeedsApproval reports whether a call must be asked. root is the host's
// working directory. Anything not explicitly allowed asks.
func (p ApprovalPolicy) NeedsApproval(root, tool string, args json.RawMessage) bool {
	verdict, ok := p.Tools[tool]
	if !ok {
		verdict = p.Default
	}
	switch verdict {
	case PolicyAllow:
		return false
	case PolicyWorkspace:
		return !insideWorkspace(root, args)
	}
	return true
}

// insideWorkspace requires an explicit path. Git metadata counts as outside because
// changing it can run commands later.
func insideWorkspace(root string, args json.RawMessage) bool {
	var a struct {
		Path string `json:"path"`
	}
	if root == "" || json.Unmarshal(args, &a) != nil || a.Path == "" {
		return false
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	target := a.Path
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return false
	}
	// Resolve the longest existing prefix, so a link inside a path that is
	// yet to be created is still followed.
	rest := ""
	for current := filepath.Clean(target); ; {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			target = filepath.Join(resolved, rest)
			break
		}
		// A dangling link would be created at its unknown target.
		if info, err := os.Lstat(current); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return false
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false
		}
		rest = filepath.Join(filepath.Base(current), rest)
		current = parent
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	for i, part := range strings.Split(rel, string(filepath.Separator)) {
		if (i == 0 && part == "..") || strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

// Approver returns the policy as an ExecutionOptions.Approver. It covers
// built-in, extension, and MCP tools and calls nested in codemode, because
// all of them pass the same authorization step. root is the host's working
// directory.
func (p ApprovalPolicy) Approver(root string) Approver {
	return func(_ context.Context, _ Conversation, call provider.ToolCallBlock, args json.RawMessage) (ApprovalRequest, bool) {
		if !p.NeedsApproval(root, call.Name, args) {
			return ApprovalRequest{}, false
		}
		return ApprovalRequest{Summary: "run " + call.Name, TTL: time.Duration(p.TTLSeconds) * time.Second}, true
	}
}
