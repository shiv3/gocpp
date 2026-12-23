package routertemporal

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/storage"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
)

// fakeRegistry implements storage.ConnectionRegistry; only LookupGlobal is used.
type fakeRegistry struct {
	storage.ConnectionRegistry
	instance string
	ok       bool
	err      error
}

func (f *fakeRegistry) LookupGlobal(context.Context, string) (string, bool, error) {
	return f.instance, f.ok, f.err
}

type fakeRun struct {
	client.WorkflowRun
	id, runID string
	out       routeCallActivityOutput
	err       error
	getCtx    context.Context
}

func (f *fakeRun) GetID() string    { return f.id }
func (f *fakeRun) GetRunID() string { return f.runID }
func (f *fakeRun) Get(ctx context.Context, valuePtr interface{}) error {
	f.getCtx = ctx
	if f.err != nil {
		return f.err
	}
	*(valuePtr.(*routeCallActivityOutput)) = f.out
	return nil
}

type fakeClient struct {
	client.Client
	startOpts client.StartWorkflowOptions
	startArgs []interface{}
	startName interface{}
	startErr  error
	run       *fakeRun
	canceled  []string
}

func (f *fakeClient) ExecuteWorkflow(_ context.Context, o client.StartWorkflowOptions, wf interface{}, args ...interface{}) (client.WorkflowRun, error) {
	f.startOpts, f.startName, f.startArgs = o, wf, args
	if f.startErr != nil {
		return nil, f.startErr
	}
	return f.run, nil
}

func (f *fakeClient) CancelWorkflow(_ context.Context, id, runID string) error {
	f.canceled = append(f.canceled, id+"/"+runID)
	return nil
}

func TestNewPanicsOnMissingArguments(t *testing.T) {
	reg := &fakeRegistry{}
	tests := []struct {
		name string
		fn   func()
	}{
		{"nil client", func() { New(nil, "q", reg) }},
		{"empty task queue", func() { New(&fakeClient{}, "", reg) }},
		{"nil registry", func() { New(&fakeClient{}, "q", nil) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic")
				}
			}()
			tc.fn()
		})
	}
}

func TestCallLocalIsNotLocal(t *testing.T) {
	r := New(&fakeClient{}, "q", &fakeRegistry{})
	if _, err := r.CallLocal(context.Background(), "CP", "Reset", nil); !errors.Is(err, storage.ErrNotLocal) {
		t.Fatalf("CallLocal err = %v, want ErrNotLocal", err)
	}
}

func TestServeRemoteNilHandlerNotImplemented(t *testing.T) {
	r := New(&fakeClient{}, "q", &fakeRegistry{})
	if err := r.ServeRemote(context.Background(), nil); !errors.Is(err, storage.ErrRouterNotImplemented) {
		t.Fatalf("ServeRemote(nil) err = %v", err)
	}
}

func TestCallRemoteRouting(t *testing.T) {
	boom := errors.New("registry down")
	tests := []struct {
		name    string
		reg     *fakeRegistry
		opts    []Option
		wantErr error
	}{
		{"registry error is returned", &fakeRegistry{err: boom}, nil, boom},
		{"unknown charge point is not local", &fakeRegistry{ok: false}, nil, storage.ErrNotLocal},
		{"empty instance id maps to no queue", &fakeRegistry{ok: true, instance: ""}, nil, storage.ErrNotLocal},
		{"custom mapper rejecting the instance", &fakeRegistry{ok: true, instance: "x"},
			[]Option{WithTaskQueueForInstance(func(string) (string, bool) { return "", false })}, storage.ErrNotLocal},
		{"custom mapper returning empty queue", &fakeRegistry{ok: true, instance: "x"},
			[]Option{WithTaskQueueForInstance(func(string) (string, bool) { return "", true })}, storage.ErrNotLocal},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeClient{}
			r := New(fc, "q", tc.reg, tc.opts...)
			_, err := r.CallRemote(context.Background(), "CP_1", "Reset", nil)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if fc.startName != nil {
				t.Fatal("no workflow must be started when routing fails")
			}
		})
	}
}

func TestCallRemoteStartsWorkflowWithConfiguredOptions(t *testing.T) {
	req := []byte(`{"type":"Hard"}`)
	fc := &fakeClient{run: &fakeRun{id: "wf", runID: "r", out: routeCallActivityOutput{Response: []byte(`{"status":"Accepted"}`)}}}
	policy := &temporal.RetryPolicy{MaximumAttempts: 3, NonRetryableErrorTypes: []string{"a"}}
	r := New(fc, "local-q", &fakeRegistry{ok: true, instance: "inst-b"},
		WithTaskQueueForInstance(func(id string) (string, bool) { return "tq-" + id, true }),
		WithWorkflowTimeouts(time.Minute, 2*time.Minute, 3*time.Second),
		WithActivityTimeouts(40*time.Second, 20*time.Second, 5*time.Second),
		WithActivityRetryPolicy(policy),
		WithWorkflowIDPrefix("pfx"),
	)
	resp, err := r.CallRemote(context.Background(), "CP/1", "Reset", req)
	if err != nil {
		t.Fatalf("CallRemote: %v", err)
	}
	if string(resp) != `{"status":"Accepted"}` {
		t.Fatalf("resp = %s", resp)
	}
	o := fc.startOpts
	if o.TaskQueue != "local-q" {
		t.Errorf("workflow task queue = %q, want the router's own queue", o.TaskQueue)
	}
	if o.WorkflowExecutionTimeout != time.Minute || o.WorkflowRunTimeout != 2*time.Minute || o.WorkflowTaskTimeout != 3*time.Second {
		t.Errorf("timeouts = %v %v %v", o.WorkflowExecutionTimeout, o.WorkflowRunTimeout, o.WorkflowTaskTimeout)
	}
	if !strings.HasPrefix(o.ID, "pfx-CP-1-Reset-") {
		t.Errorf("workflow id = %q", o.ID)
	}
	if fc.startName != routeCallWorkflowName {
		t.Errorf("workflow name = %v", fc.startName)
	}
	in := fc.startArgs[0].(routeCallWorkflowInput)
	if in.TargetTaskQueue != "tq-inst-b" || in.CPID != "CP/1" || in.Action != "Reset" {
		t.Errorf("input = %+v", in)
	}
	if in.ActivityScheduleToClose.Duration() != 40*time.Second || in.ActivityStartToClose.Duration() != 20*time.Second || in.ActivityHeartbeatTimeout.Duration() != 5*time.Second {
		t.Errorf("activity timeouts = %+v", in)
	}
	// The retry policy is copied, not shared, and the request is copied.
	if in.ActivityRetryPolicy == policy || in.ActivityRetryPolicy.MaximumAttempts != 3 {
		t.Errorf("retry policy not cloned: %+v", in.ActivityRetryPolicy)
	}
	in.ActivityRetryPolicy.NonRetryableErrorTypes[0] = "mutated"
	if policy.NonRetryableErrorTypes[0] != "a" {
		t.Error("clone shares NonRetryableErrorTypes with the configured policy")
	}
	req[0] = 'X'
	if in.Request[0] == 'X' {
		t.Error("request bytes are shared with the caller")
	}
}

func TestCallRemoteMapsErrors(t *testing.T) {
	notLocal := temporal.NewNonRetryableApplicationError("x", temporalErrorTypeNotLocal, nil)
	notImpl := temporal.NewNonRetryableApplicationError("x", temporalErrorTypeRouterNotImplemented, nil)
	other := errors.New("other")
	tests := []struct {
		name     string
		startErr error
		runErr   error
		want     error
	}{
		{"start failure passes through", other, nil, other},
		{"start failure not local", notLocal, nil, storage.ErrNotLocal},
		{"result not local", nil, notLocal, storage.ErrNotLocal},
		{"result not implemented", nil, notImpl, storage.ErrRouterNotImplemented},
		{"result other error", nil, other, other},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeClient{startErr: tc.startErr, run: &fakeRun{err: tc.runErr}}
			r := New(fc, "q", &fakeRegistry{ok: true, instance: "b"})
			_, err := r.CallRemote(context.Background(), "CP", "Reset", nil)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestCallRemoteCancelsWorkflowOnContextErrorOnlyWhenEnabled(t *testing.T) {
	for _, cancelOpt := range []bool{false, true} {
		fc := &fakeClient{run: &fakeRun{id: "wf", runID: "run", err: context.Canceled}}
		r := New(fc, "q", &fakeRegistry{ok: true, instance: "b"}, WithCancelWorkflowOnContextError(cancelOpt))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := r.CallRemote(ctx, "CP", "Reset", nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel=%v err = %v", cancelOpt, err)
		}
		if got := len(fc.canceled); (got == 1) != cancelOpt || got > 1 {
			t.Fatalf("cancel=%v: CancelWorkflow calls = %v", cancelOpt, fc.canceled)
		}
		if cancelOpt && fc.canceled[0] != "wf/run" {
			t.Fatalf("canceled %v", fc.canceled)
		}
	}
	// A result error without a done context never cancels.
	fc := &fakeClient{run: &fakeRun{err: errors.New("x")}}
	r := New(fc, "q", &fakeRegistry{ok: true, instance: "b"}, WithCancelWorkflowOnContextError(true))
	_, _ = r.CallRemote(context.Background(), "CP", "Reset", nil)
	if len(fc.canceled) != 0 {
		t.Fatalf("unexpected cancel: %v", fc.canceled)
	}
}

func TestOptionsZeroValuesKeepDefaults(t *testing.T) {
	def := defaultConfig()
	c := defaultConfig()
	for _, o := range []Option{
		WithWorkflowTimeouts(0, 0, 0),
		WithActivityTimeouts(0, 0, 0),
		WithWorkflowIDPrefix(""),
		WithTaskQueueForInstance(nil),
	} {
		o(&c)
	}
	if c.workflowExecutionTimeout != def.workflowExecutionTimeout || c.workflowRunTimeout != def.workflowRunTimeout ||
		c.workflowTaskTimeout != def.workflowTaskTimeout || c.activityScheduleToClose != def.activityScheduleToClose ||
		c.activityStartToClose != def.activityStartToClose || c.activityHeartbeatTimeout != def.activityHeartbeatTimeout ||
		c.workflowIDPrefix != def.workflowIDPrefix {
		t.Fatalf("zero values changed defaults: %+v", c)
	}
	if q, ok := c.taskQueueForInstance("inst"); !ok || q != "inst" {
		t.Fatalf("default mapper = %q %v", q, ok)
	}
	if _, ok := c.taskQueueForInstance(""); ok {
		t.Fatal("default mapper must reject an empty instance id")
	}
	// Nil options are ignored by New.
	New(&fakeClient{}, "q", &fakeRegistry{}, nil)
}

func TestOptionsOverride(t *testing.T) {
	c := defaultConfig()
	wo := worker.Options{MaxConcurrentActivityExecutionSize: 7}
	WithWorkerOptions(wo)(&c)
	WithActivityRetryPolicy(nil)(&c)
	WithWorkflowTimeouts(time.Second, 0, 0)(&c)
	if c.workerOptions.MaxConcurrentActivityExecutionSize != 7 || c.activityRetryPolicy != nil {
		t.Fatalf("overrides not applied: %+v", c)
	}
	if c.workflowExecutionTimeout != time.Second || c.workflowRunTimeout != defaultWorkflowRunTimeout {
		t.Fatalf("partial timeout override wrong: %+v", c)
	}
	if !defaultConfig().workerOptions.DisableRegistrationAliasing {
		t.Fatal("default worker options must disable registration aliasing")
	}
	if got := nonRetryableErrorTypes(); len(got) != 2 {
		t.Fatalf("nonRetryableErrorTypes = %v", got)
	}
	if workflowRegisterOptions().Name != routeCallWorkflowName || activityRegisterOptions().Name != routeCallActivityName {
		t.Fatal("register option names")
	}
}

func TestSanitizeWorkflowIDPart(t *testing.T) {
	tests := []struct {
		in     string
		maxLen int
		want   string
	}{
		{"CP_1", 96, "CP-1"},
		{"a//b  c", 96, "a-b-c"},
		{"--lead-trail--", 96, "lead-trail"},
		{"", 96, "unknown"},
		{"!!!", 96, "unknown"},
		{"日本語", 96, "unknown"},
		{"abcdefghij", 4, "abcd"},
		{"ab-cdef", 3, "ab"},
		{"abc", 0, "abc"},
	}
	for _, tc := range tests {
		if got := sanitizeWorkflowIDPart(tc.in, tc.maxLen); got != tc.want {
			t.Errorf("sanitize(%q,%d) = %q, want %q", tc.in, tc.maxLen, got, tc.want)
		}
	}
}

func TestWorkflowIDsAreUnique(t *testing.T) {
	r := New(&fakeClient{}, "q", &fakeRegistry{}).(*Router)
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		id := r.workflowID("CP", "Reset")
		if seen[id] {
			t.Fatalf("duplicate workflow id %q", id)
		}
		seen[id] = true
	}
}

func TestCloneHelpersNil(t *testing.T) {
	if cloneBytes(nil) != nil || cloneRetryPolicy(nil) != nil {
		t.Fatal("nil must stay nil")
	}
}

func TestMapTemporalErrorCases(t *testing.T) {
	other := errors.New("o")
	if mapTemporalError(nil) != nil {
		t.Fatal("nil must map to nil")
	}
	if got := mapTemporalError(other); got != other {
		t.Fatalf("plain error = %v", got)
	}
	app := temporal.NewNonRetryableApplicationError("m", "unrelated.type", nil)
	if got := mapTemporalError(app); got != error(app) {
		t.Fatalf("unrelated application error must pass through, got %v", got)
	}
	if got := mapTemporalError(temporal.NewNonRetryableApplicationError("m", temporalErrorTypeNotLocal, nil)); !errors.Is(got, storage.ErrNotLocal) {
		t.Fatalf("got %v", got)
	}
}

func TestDeliverWithoutHandlerIsNotImplemented(t *testing.T) {
	for _, a := range []*remoteActivities{nil, {}} {
		_, err := a.deliver(context.Background(), routeCallActivityInput{})
		if got := mapTemporalError(err); !errors.Is(got, storage.ErrRouterNotImplemented) {
			t.Fatalf("deliver err mapped to %v", got)
		}
	}
}

func TestActivityErrorMapping(t *testing.T) {
	other := errors.New("transient")
	tests := []struct {
		name     string
		in       error
		wantType string
	}{
		{"not local", storage.ErrNotLocal, temporalErrorTypeNotLocal},
		{"wrapped not local", errors.Join(errors.New("ctx"), storage.ErrNotLocal), temporalErrorTypeNotLocal},
		{"not implemented", storage.ErrRouterNotImplemented, temporalErrorTypeRouterNotImplemented},
	}
	for _, tc := range tests {
		var app *temporal.ApplicationError
		if !errors.As(activityError(tc.in), &app) || app.Type() != tc.wantType || !app.NonRetryable() {
			t.Errorf("%s: got %v", tc.name, activityError(tc.in))
		}
	}
	if got := activityError(other); got != other {
		t.Fatalf("other errors stay retryable and unchanged, got %v", got)
	}
}

func TestTimeDurationRoundTrip(t *testing.T) {
	if got := newTimeDuration(1500 * time.Millisecond).Duration(); got != 1500*time.Millisecond {
		t.Fatalf("round trip = %v", got)
	}
}
