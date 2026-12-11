package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gode/internal/config"
	"gode/internal/engine"
	"gode/internal/ipc"
)

func TestScheduledWorkspacePermissionsAtExecution(t *testing.T) {
	for _, policy := range []SchedulePermission{ScheduleReadOnly, ScheduleRequireApproval, ScheduleAutomatic} {
		t.Run(string(policy), func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "report.txt")
			if err := os.WriteFile(file, []byte("before"), 0600); err != nil {
				t.Fatal(err)
			}
			eng, err := engine.New(dir, "gui")
			if err != nil {
				t.Fatal(err)
			}
			defer eng.Close()
			eng.SetMCPPolicy("Auto", false)
			mgr := NewManager(eng, NewSessionStore(t.TempDir()), nil)
			first := true
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if first {
					first = false
					return sseResponse(`{"choices":[{"delta":{"tool_calls":[{"index":0,"type":"function","id":"edit","function":{"name":"editor_edit","arguments":"{\"path\":\"report.txt\",\"old_text\":\"before\",\"new_text\":\"after\",\"save\":true}"}}]},"finish_reason":"tool_calls"}]}`), nil
				}
				return sseResponse(`{"choices":[{"delta":{"content":"Done"},"finish_reason":"stop"}]}`), nil
			})}
			b := &OpenAICompatBackend{Preset: config.AIProviderPreset{ID: "fixture", BaseURL: "http://fixture.invalid", Model: "fixture"}, Service: eng, HTTPClient: client, Broker: mgr.Broker()}
			mgr.RegisterBackend(b)
			store := NewScheduledStore(t.TempDir(), dir)
			task := ScheduledTask{Name: "Check", Prompt: "Update report", Mode: ModeAgent, Permission: policy, BackendID: b.ID(), Frequency: ScheduleOnce, FirstAt: time.Now().Add(-time.Minute), Enabled: true}
			if _, err = store.SaveTask(task); err != nil {
				t.Fatal(err)
			}
			runner := StartScheduledRunner(mgr, store, dir, nil)
			defer runner.Close()
			if policy == ScheduleRequireApproval {
				run := awaitScheduledRun(t, store, RunRunning)
				deadline := time.Now().Add(4 * time.Second)
				for mgr.PendingApproval(run.SessionID) == nil && time.Now().Before(deadline) {
					time.Sleep(5 * time.Millisecond)
				}
				pending := mgr.PendingApproval(run.SessionID)
				if pending == nil || pending.ToolName != "editor_edit" {
					t.Fatalf("missing execution approval: %+v", pending)
				}
				if data, err := os.ReadFile(file); err != nil || string(data) != "before" {
					t.Fatal("file changed before approval")
				}
				mgr.ResolveApproval(run.SessionID, DecisionAllowOnce)
			}
			run := awaitScheduledRun(t, store, RunSucceeded)
			want := "after"
			if policy == ScheduleReadOnly {
				want = "before"
			}
			if data, err := os.ReadFile(file); err != nil || string(data) != want {
				t.Fatalf("%s: file %q, want %q (%v)", policy, data, want, err)
			}
			if _, err := eng.ActiveContext(context.Background()); err != nil {
				t.Fatalf("runner closed shared engine: %v", err)
			}
			stored, err := mgr.Store().Load(dir, run.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			if policy == ScheduleReadOnly && stored.Mode != ModeAsk {
				t.Fatal("read-only run was not constrained")
			}
		})
	}
}

func TestExplicitSchedulePermissionValidation(t *testing.T) {
	store := NewScheduledStore(t.TempDir(), t.TempDir())
	task := ScheduledTask{Name: "Check", Prompt: "Review", Mode: ModeAgent, Approval: ApprovalBypass, Permission: ScheduleRequireApproval, Frequency: ScheduleOnce, FirstAt: time.Now().Add(time.Hour), BackendID: "fixture"}
	saved, err := store.SaveTask(task)
	if err != nil || saved.Approval != ApprovalReview {
		t.Fatalf("policy did not constrain approval: %+v %v", saved, err)
	}
	for _, p := range []SchedulePermission{"bypass", "network_admin"} {
		task.Permission = p
		if _, err := store.SaveTask(task); err == nil {
			t.Fatalf("stored unsupported %q", p)
		}
	}
	task.Permission = ScheduleAutomatic
	task.Mode = ModePlan
	if _, err := store.SaveTask(task); err == nil {
		t.Fatal("auto permitted in read-only planning mode")
	}
}

func TestPermissionProposalRequiresKnownValues(t *testing.T) {
	for _, p := range []SchedulePermission{ScheduleReadOnly, ScheduleRequireApproval, ScheduleAutomatic} {
		m := Message{Role: "assistant", Text: proposalMarkdown(strings.Replace(proposalPayload, `"name":`, `"permission":"`+string(p)+`","name":`, 1))}
		m.captureScheduleProposal(TurnRequest{Mode: ModeAgent, Model: "mock"}, "fixture")
		if m.ScheduleProposal == nil || m.ScheduleProposal.Permission != p {
			t.Fatalf("missing suggestion %s", p)
		}
	}
	raw := proposalMarkdown(strings.Replace(proposalPayload, `"name":`, `"permission":"bypass","name":`, 1))
	if _, p := ParseScheduleProposal(raw); p != nil {
		t.Fatal("invalid permission accepted")
	}
}

func TestV2RunnerCompletesBeforePermissionUpgrade(t *testing.T) {
	store := NewScheduledStore(t.TempDir(), t.TempDir())
	owner, err := store.lock("runner-v2.lock", false)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	file := filepath.Join(store.dir, "tasks.json")
	state := scheduleState{Version: 2, Runs: []ScheduledRun{{ID: "r1", TaskID: "t", Status: RunRunning}}}
	write := func() {
		raw, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	if ok, err := store.AcquireRunner(time.Now()); ok || err == nil {
		t.Fatal("older run should finish before new permissions can be written")
	}
	state.Runs[0].Status = RunSucceeded
	write()
	if ok, err := store.AcquireRunner(time.Now()); !ok || err != nil {
		t.Fatalf("migration: %v", err)
	}
	defer store.ReleaseRunner()
	got, err := store.read()
	if err != nil || got.Version != scheduleStoreVersion || got.Runs[0].Status != RunSucceeded {
		t.Fatalf("previous run lost: %+v, %v", got, err)
	}
}

// CLI agents must attach to the per-run service even when using the same project
// as a GUI with a different permission policy.
func TestScheduledNativeWorkspaceHasDedicatedPermissionEndpoint(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "report.txt")
	if err := os.WriteFile(file, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	host, err := engine.New(dir, "gui")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	host.SetMCPPolicy("Auto", true)
	mgr := NewManager(host, NewSessionStore(t.TempDir()), nil)
	b := &ClaudeCLIBackend{}
	mgr.RegisterBackend(b)
	r := &ScheduledRunner{manager: mgr, store: NewScheduledStore(t.TempDir(), dir), root: dir}
	task := ScheduledTask{BackendID: b.ID(), Mode: ModeAgent, Permission: ScheduleReadOnly}
	task.SetPermission(ScheduleReadOnly)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	env, err := r.prepareEnvironment(ctx, task, ScheduledRun{ID: "one", SessionID: "test-one"})
	if err != nil {
		t.Fatal(err)
	}
	defer env.close()
	if env.isolated || env.attachRoot == dir || env.service.Engine != host {
		t.Fatal("a workspace task needs its own endpoint on the original engine")
	}
	cli, err := ipc.Dial(env.attachRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	if _, err := cli.ReadFile(ctx, "report.txt", 1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.EditFile(ctx, engine.EditRequest{Path: "report.txt", FullFile: true, NewText: "after", Save: true}); err == nil {
		t.Fatal("direct IPC write skipped the run's read-only permission")
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "before" {
		t.Fatalf("unexpected change: %q, %v", data, err)
	}
}
