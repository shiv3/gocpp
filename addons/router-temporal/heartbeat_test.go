package routertemporal

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

// A charge point that takes longer than the activity heartbeat timeout to
// answer (default 10 s, the call timeout is 30 s) must not fail the remote
// call: the delivery activity heartbeats while the handler runs.
func TestDeliveryHeartbeatsWhileTheHandlerRuns(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	suite.SetDisableRegistrationAliasing(true)
	env := suite.NewTestWorkflowEnvironment()
	var calls atomic.Int32
	acts := &remoteActivities{handler: func(ctx context.Context, _, _ string, _ []byte) ([]byte, error) {
		calls.Add(1)
		select {
		case <-time.After(1200 * time.Millisecond): // the charge point answers late
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return []byte(`{"status":"Accepted"}`), nil
	}}
	env.RegisterWorkflowWithOptions(routeCallWorkflow, workflow.RegisterOptions{Name: routeCallWorkflowName})
	env.RegisterActivityWithOptions(acts.deliver, activity.RegisterOptions{Name: routeCallActivityName})
	cfg := defaultConfig()
	env.ExecuteWorkflow(routeCallWorkflowName, routeCallWorkflowInput{
		CPID: "CP_1", Action: "Reset", Request: []byte(`{}`), TargetTaskQueue: "b",
		ActivityScheduleToClose:  newTimeDuration(9 * time.Second),
		ActivityStartToClose:     newTimeDuration(3 * time.Second),
		ActivityHeartbeatTimeout: newTimeDuration(400 * time.Millisecond),
		ActivityRetryPolicy:      cloneRetryPolicy(cfg.activityRetryPolicy),
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}
	var out routeCallActivityOutput
	if err := env.GetWorkflowResult(&out); err != nil || string(out.Response) != `{"status":"Accepted"}` {
		t.Fatalf("result %s, %v", out.Response, err)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("handler ran %d times, want 1", n)
	}
}

func TestHeartbeatEvery(t *testing.T) {
	for _, c := range []struct{ timeout, want time.Duration }{
		{0, 0},
		{10 * time.Second, 10 * time.Second / 3},
		{30 * time.Millisecond, 10 * time.Millisecond},
		{3 * time.Millisecond, 10 * time.Millisecond},
	} {
		if got := heartbeatEvery(c.timeout); got != c.want {
			t.Errorf("heartbeatEvery(%v) = %v, want %v", c.timeout, got, c.want)
		}
	}
}
