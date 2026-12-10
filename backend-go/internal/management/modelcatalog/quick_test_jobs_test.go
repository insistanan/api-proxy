package modelcatalog

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func quickPlan() QuickTestPlan {
	return QuickTestPlan{Protocol: "chat", ChannelID: "stable", Model: "model", Mode: "message", Inputs: []QuickTestInput{{Kind: "message", Body: json.RawMessage(`{"messages":[{"role":"user","content":"hello"}],"stream":true}`)}}}
}

func TestQuickTestJobs_RunDetachedAndRestoreCompletedResult(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tests.db")
	store, err := OpenTestStore(ctx, path)
	require.NoError(t, err)
	started, release := make(chan struct{}), make(chan struct{})
	jobs, err := NewQuickTestJobs(store, func(ctx context.Context, plan QuickTestPlan, input QuickTestInput, progress func(QuickTestResult)) (QuickTestResult, error) {
		close(started)
		progress(QuickTestResult{Kind: input.Kind, Status: "running", Text: "partial"})
		<-release
		return QuickTestResult{Kind: input.Kind, Status: "passed", Text: "finished"}, nil
	})
	require.NoError(t, err)
	task, err := jobs.Start(quickPlan())
	require.NoError(t, err)
	<-started
	_, err = jobs.Start(quickPlan())
	require.ErrorIs(t, err, ErrQuickTestBusy)
	view, cancel := context.WithCancel(ctx)
	cancel()
	_, err = jobs.Latest(view, "chat", "stable", "message")
	require.NoError(t, err)
	close(release)
	jobs.workers.Wait()
	got, err := jobs.Latest(ctx, "chat", "stable", "message")
	require.NoError(t, err)
	require.Equal(t, task.ID, got.ID)
	require.Equal(t, "completed", got.Status)
	require.Equal(t, "finished", got.Results[0].Text)
	records, err := store.List(ctx, "chat")
	require.NoError(t, err)
	require.Equal(t, "passed", records[0].Status)
	require.NoError(t, jobs.Close())
	require.NoError(t, store.Close())
	reopened, err := OpenTestStore(ctx, path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reopened.Close()) })
	saved, err := reopened.latestQuickTest(ctx, "chat", "stable", "message")
	require.NoError(t, err)
	require.Equal(t, "finished", saved.Results[0].Text)
}

func TestQuickTestJobs_BatchContinuesAfterRequestFailure(t *testing.T) {
	store, err := OpenTestStore(context.Background(), filepath.Join(t.TempDir(), "tests.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	var called []string
	jobs, err := NewQuickTestJobs(store, func(ctx context.Context, plan QuickTestPlan, input QuickTestInput, progress func(QuickTestResult)) (QuickTestResult, error) {
		called = append(called, input.Kind)
		if input.Kind == "tools" {
			return QuickTestResult{}, fmt.Errorf("request failed")
		}
		return QuickTestResult{Status: "passed"}, nil
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, jobs.Close()) })
	plan := quickPlan()
	plan.Mode = "capabilities"
	plan.Inputs = nil
	for _, kind := range []string{"vision", "tools", "thinking"} {
		plan.Inputs = append(plan.Inputs, QuickTestInput{Kind: kind, Body: json.RawMessage(`{}`), Expected: json.RawMessage(`"A"`)})
	}
	_, err = jobs.Start(plan)
	require.NoError(t, err)
	jobs.workers.Wait()
	got, err := jobs.Latest(context.Background(), "chat", "stable", "capabilities")
	require.NoError(t, err)
	require.Equal(t, []string{"vision", "tools", "thinking"}, called)
	require.Equal(t, "failed", got.Status)
	require.Equal(t, "error", got.Results[1].Status)
	require.Equal(t, "passed", got.Results[2].Status)
}

func TestQuickTestJobs_StopAndRestartDoNotReplay(t *testing.T) {
	ctx := context.Background()
	store, err := OpenTestStore(ctx, filepath.Join(t.TempDir(), "tests.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	jobs, err := NewQuickTestJobs(store, func(ctx context.Context, plan QuickTestPlan, input QuickTestInput, progress func(QuickTestResult)) (QuickTestResult, error) {
		<-ctx.Done()
		return QuickTestResult{}, ctx.Err()
	})
	require.NoError(t, err)
	task, err := jobs.Start(quickPlan())
	require.NoError(t, err)
	_, err = jobs.Cancel(ctx, "chat", "stable", "message", "stale-id")
	require.ErrorIs(t, err, ErrQuickTestNotFound)
	_, err = jobs.Cancel(ctx, "chat", "stable", "message", task.ID)
	require.NoError(t, err)
	jobs.workers.Wait()
	got, err := jobs.Latest(ctx, "chat", "stable", "message")
	require.NoError(t, err)
	require.Equal(t, "cancelled", got.Status)
	require.NoError(t, jobs.Close())
	task.Status = "running"
	require.NoError(t, store.saveQuickTest(ctx, *task))
	restarted, err := NewQuickTestJobs(store, func(context.Context, QuickTestPlan, QuickTestInput, func(QuickTestResult)) (QuickTestResult, error) {
		t.Error("重启不得重放模型请求")
		return QuickTestResult{}, nil
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, restarted.Close()) })
	got, err = restarted.Latest(ctx, "chat", "stable", "message")
	require.NoError(t, err)
	require.Equal(t, "interrupted", got.Status)
}
