package continuous

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

// A task whose phase always ends at once without progress (here: a lost
// race) must not be dispatched again and again inside one Tick. Before the
// fix Tick reselected it endlessly, never returned, never ran the other
// tasks and piled up goroutines blocked on the result channel.
func TestTickDoesNotSpinOnInstantTask(t *testing.T) {
	ctx := context.Background()
	r, c := newTaskRuntime(t, newMemoryStore())
	defer r.Close()
	var spins, others atomic.Int32
	reg := TaskRegistry{}
	if err := reg.Register(TaskDefinition{Kind: "spin", Version: 1,
		Initial: func(json.RawMessage) (Next, error) { return Next{Phase: "run"}, nil },
		Phases: map[string]func(context.Context, TaskContext) (Next, error){
			"run": func(context.Context, TaskContext) (Next, error) {
				spins.Add(1)
				return Next{}, ErrTaskAborting
			},
		}}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(TaskDefinition{Kind: "work", Version: 1,
		Initial: func(json.RawMessage) (Next, error) { return Next{Phase: "run"}, nil },
		Phases: map[string]func(context.Context, TaskContext) (Next, error){
			"run": func(context.Context, TaskContext) (Next, error) {
				others.Add(1)
				return Next{Outcome: "completed"}, nil
			},
		}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.CreateTask(ctx, reg, c.ID, TaskSpec{Kind: "spin"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := r.CreateTask(ctx, reg, c.ID, TaskSpec{Kind: "work"}); err != nil {
			t.Fatal(err)
		}
	}
	sched := NewTaskScheduler(r, reg)
	sched.Workers = 1
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	deadline := time.Now().Add(5 * time.Second)
	for others.Load() < 3 && time.Now().Before(deadline) {
		if _, _, err := sched.Tick(tctx); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if others.Load() != 3 {
		t.Fatalf("other tasks ran %d of 3 times; the instant task starved them (spins=%d)", others.Load(), spins.Load())
	}
	if n := spins.Load(); n > 1000 {
		t.Fatalf("instant task dispatched %d times", n)
	}
}
