package continuous

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/patriceckhart/zot/packages/core"
	"github.com/patriceckhart/zot/packages/provider"
)

// policyServer hosts a scripted conversation whose "effect" tool needs an
// approval under a real policy.
func policyServer(t *testing.T) (*HostServer, *effectTool, chan struct{}) {
	t.Helper()
	policy, err := ParseApprovalPolicy([]byte(`{"tools":{"read":"allow"}}`))
	if err != nil {
		t.Fatal(err)
	}
	tool := &effectTool{name: "effect"}
	h := newHarness(t, newMemoryStore(), []scriptStep{
		{calls: []provider.ToolCallBlock{call("c1", "effect", `{"n":1}`)}},
		{text: "done"},
	}, tool)
	host, err := NewHost(h.r, h.svc.currentEngine(), HostOptions{Execution: ExecutionOptions{Approver: policy.Approver("")}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); host.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done; h.r.Close() })
	stopped := make(chan struct{}, 1)
	return &HostServer{Host: host, Engine: h.svc.currentEngine(), Version: "test", ApprovalPolicy: &policy, Shutdown: func() { stopped <- struct{}{} }}, tool, stopped
}

// nextOverview reads frames until the conversation reaches an activity.
func nextOverview(t *testing.T, c *hostClient, activity string) ConversationSummary {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		frame := c.read()
		if frame["type"] != "overview" {
			continue
		}
		raw, _ := json.Marshal(frame["overview"])
		var o Overview
		if err := json.Unmarshal(raw, &o); err != nil {
			t.Fatal(err)
		}
		for _, s := range o.Conversations {
			if s.Activity == activity {
				return s
			}
		}
	}
	t.Fatalf("activity %s never reported", activity)
	return ConversationSummary{}
}

func TestHostPolicyOverviewAndShutdown(t *testing.T) {
	server, tool, stopped := policyServer(t)
	c := dialHost(t, server)
	hello := c.must("hello", nil)
	if hello["protocol_version"] != float64(ProtocolVersion) || hello["min_client_version"] != float64(MinClientVersion) {
		t.Fatalf("hello: %v", hello)
	}
	if caps := hello["capabilities"].(map[string]any); caps["approval_policy"] != true || caps["runtime_watch"] != true || caps["shutdown"] != true || caps["reload"] != false {
		t.Fatalf("capabilities: %v", caps)
	}
	if p := c.must("runtime.status", nil)["approval_policy"].(map[string]any); p["default"] != PolicyAsk {
		t.Fatalf("policy: %v", p)
	}
	id := c.must("conversation.create", map[string]any{"workspace": "w"})["id"].(string)
	watch := dialHost(t, server)
	full := watch.must("runtime.watch", nil)["overview"].(map[string]any)
	if rows := full["conversations"].([]any); len(rows) != 1 || rows[0].(map[string]any)["activity"] != ActivityIdle {
		t.Fatalf("initial overview: %v", full)
	}

	c.must("conversation.submit", map[string]any{"id": id, "content": "go"})
	waiting := nextOverview(t, watch, ActivityApproval)
	if waiting.ID != id || len(waiting.Approvals) != 1 || len(waiting.Tools) != 1 || waiting.Tools[0] != "effect" {
		t.Fatalf("waiting: %+v", waiting)
	}
	if tool.calls.Load() != 0 {
		t.Fatal("tool ran without a decision")
	}

	// An idle stop is refused with the reasons, and admission reopens.
	refused := c.must("runtime.shutdown", nil)
	kinds := map[string]bool{}
	for _, b := range refused["blockers"].([]any) {
		kinds[b.(map[string]any)["kind"].(string)] = true
	}
	if refused["stopping"] != false || !kinds["run"] || !kinds["approval"] {
		t.Fatalf("shutdown: %v", refused)
	}
	select {
	case <-stopped:
		t.Fatal("host stopped with work pending")
	default:
	}

	// A waiting stop refuses new input and completes with the work.
	stopper := dialHost(t, server)
	stopID := stopper.send("runtime.shutdown", map[string]any{"wait": true})
	deadline := time.Now().Add(5 * time.Second)
	for server.Host.draining.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("host never drained")
		}
		time.Sleep(time.Millisecond)
	}
	if resp := c.call("conversation.submit", map[string]any{"id": id, "content": "late"}); resp["code"] != "stopping" {
		t.Fatalf("submission during shutdown: %v", resp)
	}
	c.must("approval.decide", map[string]any{"id": waiting.Approvals[0], "allow": true})
	if got := nextOverview(t, watch, ActivityFinished); got.Usage.Known+got.Usage.Unknown == 0 || len(got.Approvals) != 0 {
		t.Fatalf("finished: %+v", got)
	}
	if resp := stopper.read(); resp["id"] != stopID || resp["data"].(map[string]any)["stopping"] != true {
		t.Fatalf("shutdown answer: %v", resp)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown hook not called")
	}
	if tool.calls.Load() != 1 {
		t.Fatalf("effect ran %d times", tool.calls.Load())
	}
}

func TestShutdownNeedsAdminAndSupport(t *testing.T) {
	server, _, _, _ := newHostServer(t, map[string]Role{"approve-secret": RoleApprove, "admin-secret": RoleAdmin})
	c := dialHost(t, server)
	c.must("hello", map[string]any{"token": "approve-secret"})
	if resp := c.call("runtime.shutdown", nil); resp["code"] != "forbidden" {
		t.Fatalf("approve role: %v", resp)
	}
	c = dialHost(t, server)
	c.must("hello", map[string]any{"token": "admin-secret"})
	if resp := c.call("runtime.shutdown", nil); resp["code"] != "unsupported" {
		t.Fatalf("no hook: %v", resp)
	}
}

func TestAbortedApprovalLeavesTheOverview(t *testing.T) {
	server, tool, _ := policyServer(t)
	c := dialHost(t, server)
	id := c.must("conversation.create", map[string]any{"workspace": "w"})["id"].(string)
	watch := dialHost(t, server)
	watch.must("runtime.watch", nil)
	c.must("conversation.submit", map[string]any{"id": id, "content": "go"})
	nextOverview(t, watch, ActivityApproval)
	c.must("conversation.abort", map[string]any{"id": id})
	if got := nextOverview(t, watch, ActivityAborted); len(got.Approvals) != 0 {
		t.Fatalf("aborted run still asks: %+v", got)
	}
	if blockers, err := server.Host.ShutdownBlockers(context.Background()); err != nil || len(blockers) != 0 {
		t.Fatalf("blockers after abort: %v %v", blockers, err)
	}
	if tool.calls.Load() != 0 {
		t.Fatal("aborted tool ran")
	}
}

func TestViewWatchCarriesLivePartials(t *testing.T) {
	r, p := livePartialFixture(t, time.Hour)
	p.add("preview", core.EvTextDelta{Delta: "preview"})
	host, err := NewHost(r, EngineFunc(func(context.Context, Conversation) (*core.Agent, error) { return nil, ErrNoEngine }), HostOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := dialHost(t, &HostServer{Host: host})
	c.must("conversation.watch", map[string]any{"id": p.base.ConversationID, "after": mustSnap(t, r).Revision(), "mode": "view", "live_partials": true})
	for {
		frame := c.read()
		if frame["type"] != "partial" {
			continue
		}
		if text := frame["partial"].(map[string]any)["text"]; text != "preview" {
			t.Fatalf("partial: %v", frame)
		}
		return
	}
}
