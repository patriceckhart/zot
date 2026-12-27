package continuous

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/patriceckhart/zot/packages/continuous/storage"
)

// The overview is a compact, host-wide projection for clients that supervise
// many conversations. It carries states and counters, never transcript text
// or tool arguments.

// Conversation activity states of a ConversationSummary.
const (
	ActivityIdle     = "idle"     // nothing ran yet
	ActivityQueued   = "queued"   // input waits, nothing runs
	ActivityRunning  = "running"  // a model request or tool is active
	ActivityApproval = "approval" // parked on a human decision
	ActivityRecovery = "recovery" // held by the recovery policy
	ActivityFinished = "finished" // the last run completed
	ActivityFailed   = "failed"   // the last run failed
	ActivityAborted  = "aborted"  // the last run was aborted
)

// ConversationSummary is the overview row of one conversation.
type ConversationSummary struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Created  time.Time `json:"created"`
	Provider string    `json:"provider"`
	Model    string    `json:"model"`
	Parent   *Parent   `json:"parent,omitempty"`
	Owner    *Owner    `json:"owner,omitempty"`
	Activity string    `json:"activity"`
	// Tools names the unfinished tool calls of the active run.
	Tools []string `json:"tools,omitempty"`
	// RunID and Error describe the active or, without one, the last run.
	RunID string `json:"run_id,omitempty"`
	Error string `json:"error,omitempty"`
	// RecoveryDetail explains what continuing a held run would do.
	RecoveryDetail string      `json:"recovery_detail,omitempty"`
	Queued         int         `json:"queued"`
	Approvals      []string    `json:"approvals,omitempty"`
	Usage          UsageTotals `json:"usage"`
	// Updated is the commit time of the newest transcript entry.
	Updated time.Time `json:"updated,omitzero"`
}

// Overview is every conversation's summary at one committed revision.
type Overview struct {
	Revision      uint64                `json:"revision"`
	Conversations []ConversationSummary `json:"conversations"`
}

// Overview summarizes every conversation of the store.
func (h *Host) Overview(ctx context.Context) (Overview, error) {
	snap, err := h.r.Snapshot(ctx)
	if err != nil {
		return Overview{}, err
	}
	out := Overview{Revision: snap.Revision(), Conversations: []ConversationSummary{}}
	err = pageAll(snap, "conversation/", func(row storage.Record) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		s, err := h.summarize(ctx, snap, strings.TrimPrefix(row.Key, "conversation/"))
		if err == nil {
			out.Conversations = append(out.Conversations, s)
		}
		return err
	})
	return out, err
}

// WatchOverview delivers the summaries of conversations changed after a
// revision until ctx ends. Commits read together are combined, so a consumer
// sees the latest state, not every intermediate one. A cursor outside
// retained history yields storage.ErrCursor.
func (h *Host) WatchOverview(ctx context.Context, after uint64, visit func(Overview) error) error {
	cursor := after
	for {
		commits, err := h.r.Scan(ctx, cursor, 100)
		if err != nil {
			return err
		}
		if len(commits) == 0 {
			if err := h.r.Wait(ctx, cursor); err != nil {
				return err
			}
			continue
		}
		touched := map[string]bool{}
		for _, cm := range commits {
			cursor = cm.Revision
			for _, op := range cm.Operations {
				if id := summaryConversation(op); id != "" {
					touched[id] = true
				}
			}
		}
		if len(touched) == 0 {
			continue
		}
		snap, err := h.r.Snapshot(ctx)
		if err != nil {
			return err
		}
		ids := make([]string, 0, len(touched))
		for id := range touched {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		change := Overview{Revision: cursor, Conversations: []ConversationSummary{}}
		for _, id := range ids {
			s, err := h.summarize(ctx, snap, id)
			if errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			change.Conversations = append(change.Conversations, s)
		}
		if len(change.Conversations) == 0 {
			continue
		}
		if err := visit(change); err != nil {
			return err
		}
	}
}

// summaryConversation names the conversation whose summary an operation can
// change, or "". Streamed checkpoints and progress never change a summary.
func summaryConversation(op storage.Operation) string {
	prefix, rest, ok := strings.Cut(op.Key, "/")
	if !ok {
		return ""
	}
	switch prefix {
	case "conversation", "chain", "run":
		return rest
	case "queue", "usage":
		id, _, _ := strings.Cut(rest, "/")
		return id
	case "approval", "task", "outbox":
		// The recovery policy announces held runs through the outbox.
		var v struct {
			ConversationID string `json:"conversation_id"`
		}
		if op.Delete || json.Unmarshal(op.Value, &v) != nil {
			return ""
		}
		return v.ConversationID
	}
	return ""
}

func (h *Host) summarize(ctx context.Context, snap storage.Snapshot, id string) (ConversationSummary, error) {
	c, err := conversation(snap, id)
	if err != nil {
		return ConversationSummary{}, err
	}
	s := ConversationSummary{ID: c.ID, Title: c.Title, Created: c.Created, Provider: c.Config.Provider, Model: c.Config.Model, Parent: c.Parent, Owner: c.Owner, Activity: ActivityIdle}
	if s.Usage, err = usageTotals(ctx, snap, id); err != nil {
		return s, err
	}
	if err := pageAll(snap, "queue/"+id+"/", func(storage.Record) error { s.Queued++; return nil }); err != nil {
		return s, err
	}
	if c.EntrySequence > 0 {
		e, ok, err := read[Entry](snap, entryKey(id, c.EntrySequence))
		if err != nil {
			return s, err
		}
		if ok {
			s.Updated = e.Time
		}
	}
	run, ok, err := runView(snap, id)
	if err != nil {
		return s, err
	}
	h.mu.Lock()
	held := h.heldConversations[id]
	h.mu.Unlock()
	active := ok && run.Phase != "done"
	if ok {
		s.RunID, s.Error = run.ID, run.Error
	}
	if active {
		// An aborted run can leave undecided records behind. Only those of
		// the active run still need a person.
		pending, err := pendingApprovals(snap, id)
		if err != nil {
			return s, err
		}
		for _, a := range pending {
			if a.RunID == run.ID {
				s.Approvals = append(s.Approvals, a.ID)
			}
		}
	}
	switch {
	case active && held:
		s.Activity = ActivityRecovery
		chain, ok, err := read[Chain](snap, chainKey(id))
		if err != nil {
			return s, err
		}
		if ok {
			plan, err := planChain(snap, chain)
			if err != nil {
				return s, err
			}
			s.RecoveryDetail = plan.Detail
		}
	case active && len(s.Approvals) > 0:
		s.Activity = ActivityApproval
	case active:
		s.Activity = ActivityRunning
	case s.Queued > 0 && !c.QueueHeld:
		s.Activity = ActivityQueued
	case ok && run.Outcome == "failed":
		s.Activity = ActivityFailed
	case ok && run.Outcome == "aborted":
		s.Activity = ActivityAborted
	case ok:
		s.Activity = ActivityFinished
	}
	if active {
		for _, t := range run.Tools {
			if t.State != "done" {
				s.Tools = append(s.Tools, t.Name)
			}
		}
	}
	return s, nil
}

// ErrStopping refuses new input while a controlled shutdown is in progress.
var ErrStopping = errors.New("continuous host is stopping")

// ShutdownBlocker is one kind of unfinished work that prevents an idle stop.
type ShutdownBlocker struct {
	Kind           string `json:"kind"`
	ConversationID string `json:"conversation_id"`
	Count          int    `json:"count"`
}

// ShutdownBlockers lists unfinished work: active runs, queued inputs,
// pending approvals, and live tasks such as timers and background work. All
// of it is durable, stopping anyway leaves it to recovery at the next start.
func (h *Host) ShutdownBlockers(ctx context.Context) ([]ShutdownBlocker, error) {
	snap, err := h.r.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	counts := map[ShutdownBlocker]int{}
	add := func(kind, id string) { counts[ShutdownBlocker{Kind: kind, ConversationID: id}]++ }
	if err := pageAll(snap, "chain/", func(row storage.Record) error {
		add("run", strings.TrimPrefix(row.Key, "chain/"))
		return nil
	}); err != nil {
		return nil, err
	}
	if err := pageAll(snap, "queue/", func(row storage.Record) error {
		id, _, _ := strings.Cut(strings.TrimPrefix(row.Key, "queue/"), "/")
		c, err := conversation(snap, id)
		if err != nil {
			return err
		}
		// Held input starts nothing until a person submits again.
		if !c.QueueHeld {
			add("queued", id)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := pageAll(snap, "task/", func(row storage.Record) error {
		var t Task
		if json.Unmarshal(row.Value, &t) != nil {
			return storage.ErrCorrupt
		}
		switch {
		case t.State == "terminal":
		case t.WaitApproval != "":
			add("approval", t.ConversationID)
		default:
			add("task", t.ConversationID)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	out := make([]ShutdownBlocker, 0, len(counts))
	for b, n := range counts {
		b.Count = n
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ConversationID != out[j].ConversationID {
			return out[i].ConversationID < out[j].ConversationID
		}
		return out[i].Kind < out[j].Kind
	})
	return out, nil
}

// prepareShutdown closes admission and reports what still blocks an idle
// stop. With wait it returns only once nothing does. Admission reopens when
// the host is not going to stop, including when the caller goes away.
func (h *Host) prepareShutdown(ctx context.Context, wait, force bool) (stop bool, blockers []ShutdownBlocker, err error) {
	h.admission.Lock()
	h.draining.Add(1)
	h.admission.Unlock()
	defer func() {
		if !stop {
			h.draining.Add(-1)
		}
	}()
	for {
		snap, err := h.r.Snapshot(ctx)
		if err != nil {
			return false, nil, err
		}
		blockers, err := h.ShutdownBlockers(ctx)
		if err != nil {
			return false, nil, err
		}
		if len(blockers) == 0 || force {
			return true, blockers, nil
		}
		if !wait {
			return false, blockers, nil
		}
		if err := h.r.Wait(ctx, snap.Revision()); err != nil {
			return false, nil, err
		}
	}
}
