package routertemporal

import (
	"context"
	"errors"
	"time"

	"github.com/shiv3/gocpp/core/storage"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	routeCallWorkflowName = "gocpp.router_temporal.RouteCall"
	routeCallActivityName = "gocpp.router_temporal.DeliverCall"

	temporalErrorTypeNotLocal             = "gocpp.storage.ErrNotLocal"
	temporalErrorTypeRouterNotImplemented = "gocpp.storage.ErrRouterNotImplemented"
)

type routeCallWorkflowInput struct {
	CPID                     string
	Action                   string
	Request                  []byte
	TargetTaskQueue          string
	ActivityScheduleToClose  timeDuration
	ActivityStartToClose     timeDuration
	ActivityHeartbeatTimeout timeDuration
	ActivityRetryPolicy      *temporal.RetryPolicy
}

type routeCallActivityInput struct {
	CPID    string
	Action  string
	Request []byte
}

type routeCallActivityOutput struct {
	Response []byte
}

type remoteActivities struct {
	handler storage.RemoteHandler
}

func routeCallWorkflow(ctx workflow.Context, input routeCallWorkflowInput) (routeCallActivityOutput, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		TaskQueue:              input.TargetTaskQueue,
		ScheduleToCloseTimeout: input.ActivityScheduleToClose.Duration(),
		StartToCloseTimeout:    input.ActivityStartToClose.Duration(),
		HeartbeatTimeout:       input.ActivityHeartbeatTimeout.Duration(),
		RetryPolicy:            input.ActivityRetryPolicy,
		DisableEagerExecution:  true,
		Summary:                input.CPID + " " + input.Action,
	})

	var out routeCallActivityOutput
	err := workflow.ExecuteActivity(ctx, routeCallActivityName, routeCallActivityInput{
		CPID:    input.CPID,
		Action:  input.Action,
		Request: cloneBytes(input.Request),
	}).Get(ctx, &out)
	if err != nil {
		return routeCallActivityOutput{}, err
	}
	out.Response = cloneBytes(out.Response)
	return out, nil
}

func (a *remoteActivities) deliver(ctx context.Context, input routeCallActivityInput) (routeCallActivityOutput, error) {
	if a == nil || a.handler == nil {
		return routeCallActivityOutput{}, temporal.NewNonRetryableApplicationError(
			storage.ErrRouterNotImplemented.Error(),
			temporalErrorTypeRouterNotImplemented,
			nil,
		)
	}

	// The handler waits for the charge point's answer (up to the call
	// timeout, 30 s by default), longer than the heartbeat timeout (10 s by
	// default): heartbeat while it runs, or Temporal fails the attempt and
	// retries it, sending the CALL again.
	if activity.IsActivity(ctx) {
		if every := heartbeatEvery(activity.GetInfo(ctx).HeartbeatTimeout); every > 0 {
			stop := make(chan struct{})
			defer close(stop)
			go func() {
				t := time.NewTicker(every)
				defer t.Stop()
				for {
					select {
					case <-stop:
						return
					case <-ctx.Done():
						return
					case <-t.C:
						activity.RecordHeartbeat(ctx)
					}
				}
			}()
		}
	}
	resp, err := a.handler(ctx, input.CPID, input.Action, cloneBytes(input.Request))
	if err != nil {
		return routeCallActivityOutput{}, activityError(err)
	}
	return routeCallActivityOutput{Response: cloneBytes(resp)}, nil
}

// heartbeatEvery is the heartbeat interval for a heartbeat timeout: a third
// of it, at least 10 ms; 0 when there is no heartbeat timeout.
func heartbeatEvery(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return 0
	}
	return max(timeout/3, 10*time.Millisecond)
}

func activityError(err error) error {
	switch {
	case errors.Is(err, storage.ErrNotLocal):
		return temporal.NewNonRetryableApplicationError(
			storage.ErrNotLocal.Error(),
			temporalErrorTypeNotLocal,
			nil,
		)
	case errors.Is(err, storage.ErrRouterNotImplemented):
		return temporal.NewNonRetryableApplicationError(
			storage.ErrRouterNotImplemented.Error(),
			temporalErrorTypeRouterNotImplemented,
			nil,
		)
	default:
		return err
	}
}

func workflowRegisterOptions() workflow.RegisterOptions {
	return workflow.RegisterOptions{Name: routeCallWorkflowName}
}

func activityRegisterOptions() activity.RegisterOptions {
	return activity.RegisterOptions{Name: routeCallActivityName}
}

func nonRetryableErrorTypes() []string {
	return []string{
		temporalErrorTypeNotLocal,
		temporalErrorTypeRouterNotImplemented,
	}
}
