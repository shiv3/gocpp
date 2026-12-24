package linkgrpc_test

import (
	"context"
	"fmt"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	linkgrpc "github.com/shiv3/gocpp/addons/link-grpc"
	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/cp"
	"github.com/shiv3/gocpp/csms"
	"github.com/shiv3/gocpp/gateway"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
)

// eventLog is a Metrics sink that keeps every event as a string.
type eventLog struct {
	mu sync.Mutex
	ev []string
}

func (l *eventLog) add(s string) { l.mu.Lock(); l.ev = append(l.ev, s); l.mu.Unlock() }
func (l *eventLog) has(s string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.ev, s)
}
func (l *eventLog) AttachResult(proto uint32, result string) {
	l.add(fmt.Sprintf("attach %d %s", proto, result))
}
func (l *eventLog) UpstreamRequest(pool, ver, action, outcome string, _ time.Duration) {
	l.add(fmt.Sprintf("up %s %s %s %s", pool, ver, action, outcome))
}
func (l *eventLog) DownstreamCall(pool, ver, action, outcome string) {
	l.add(fmt.Sprintf("down %s %s %s %s", pool, ver, action, outcome))
}
func (l *eventLog) Unsupported(dir, what string) { l.add("unsupported " + dir + " " + what) }

// The Metrics doc comment lists the outcomes: "result" for a CALL answered with
// a CALLRESULT on both directions, and an "ok" attach on each end.
func TestLink_MetricsReportAttachAndOutcomes(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreAnyFunction("google.golang.org/grpc/internal/grpcsync.(*CallbackSerializer).run"))
	gwLog, beLog := &eventLog{}, &eventLog{}
	tp := newTopology(t, linkgrpc.WithGatewayMetrics(gwLog), linkgrpc.WithGatewayVersion("gw-build-7"), linkgrpc.WithMaxInFlight(8))
	defer tp.close()
	// Build the backend by hand to give it a metrics sink and keepalive settings.
	be := linkgrpc.NewBackend(linkgrpc.StaticTargets(tp.addr),
		linkgrpc.WithDialOptions(grpc.WithTransportCredentials(insecure.NewCredentials())),
		linkgrpc.WithResolveInterval(50*time.Millisecond), linkgrpc.WithDrainTimeout(5*time.Second),
		linkgrpc.WithBackendMetrics(beLog),
		linkgrpc.WithClientKeepalive(keepalive.ClientParameters{Time: 30 * time.Second, Timeout: 10 * time.Second, PermitWithoutStream: true}),
	)
	srv := csms.NewServer(csms.WithGatewayLink(be), csms.WithBackendInfo(gateway.BackendInfo{Version: "v9", Pool: "default"}), csms.WithSessionRegistry(tp.reg))
	require.NoError(t, csms.On(srv, bootMsg, func(ctx context.Context, c *csms.Conn, r bootReq) (bootResp, error) {
		_, err := csms.Call(ctx, c, resetMsg, resetReq{Type: "Soft"})
		require.NoError(t, err)
		return ok(ctx, c, r)
	}))
	runCtx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.ServeGateway(runCtx) }()
	defer func() { stop(); <-done; srv.Close() }()
	require.Eventually(t, func() bool { return len(be.Gateways()) == 1 && tp.link.Available("default") }, 5*time.Second, 10*time.Millisecond)

	c := tp.client()
	defer c.Close()
	require.NoError(t, cp.On(c, resetMsg, func(context.Context, resetReq) (resetResp, error) { return resetResp{Status: "Accepted"}, nil }))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := cp.Call(ctx, c, bootMsg, bootReq{ChargePointVendor: "x"})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return gwLog.has("up default v9 BootNotification result") && gwLog.has("down default v9 Reset result")
	}, 5*time.Second, 10*time.Millisecond, "gateway events: %v", gwLog.ev)
	gwLog.mu.Lock()
	var attached bool
	for _, e := range gwLog.ev {
		if len(e) > 7 && e[:7] == "attach " && e[len(e)-3:] == " ok" {
			attached = true
		}
	}
	gwLog.mu.Unlock()
	require.True(t, attached, "the gateway counts a successful Attach")
	require.Eventually(t, func() bool {
		beLog.mu.Lock()
		defer beLog.mu.Unlock()
		for _, e := range beLog.ev {
			if len(e) > 3 && e[len(e)-3:] == " ok" {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "backend events: %v", beLog.ev)
}

func TestNopMetricsAndReportersAreSafe(t *testing.T) {
	var m linkgrpc.Metrics = linkgrpc.NopMetrics{}
	m.AttachResult(1, "ok")
	m.UpstreamRequest("p", "v", "a", "result", time.Second)
	m.DownstreamCall("p", "v", "a", "result")
	m.Unsupported("recv", "x")
	// A Metrics without the RoutingMetrics extension is simply not told.
	linkgrpc.ReportLateReply(m, "p")
	linkgrpc.ReportOrphanResult(m, "p", "dropped")
	r := &routingRecorder{}
	linkgrpc.ReportLateReply(r, "pool-a")
	linkgrpc.ReportOrphanResult(r, "pool-a", "delivered")
	require.Equal(t, 1, r.lateN("pool-a"))
	require.Equal(t, 1, r.orphanN("pool-a/delivered"))
}

// A backend that is not attached to the gateway named by the target answers
// without touching the network: a CALL is reported as not sent (so a caller may
// retry it elsewhere) and Send/Control fail with ErrNotConnected.
func TestBackend_UnknownGatewayTarget(t *testing.T) {
	be := linkgrpc.NewBackend(linkgrpc.StaticTargets())
	ctx := context.Background()
	req := gateway.CallRequest{Target: gateway.SessionRef{GatewayID: "gw-nope", CPID: "CP_1"}, Action: "Reset", Payload: []byte(`{}`)}

	rep, err := be.Call(ctx, req)
	require.NoError(t, err, "a missing route is an outcome, not a transport error")
	require.Equal(t, gateway.NotSent, rep.Sent)
	require.ErrorIs(t, rep.Error.Err(), ocppj.ErrNotConnected)

	require.ErrorIs(t, be.Send(ctx, req), ocppj.ErrNotConnected)
	require.ErrorIs(t, be.Control(ctx, gateway.ControlRequest{Target: req.Target, Op: gateway.ControlDisconnect}), ocppj.ErrNotConnected)
	require.Empty(t, be.Gateways())

	_, found, err := be.Locate(ctx, "CP_1")
	require.NoError(t, err)
	require.False(t, found, "with no gateway attached nothing is located")
}

func TestStaticAndDNSTargets(t *testing.T) {
	got, err := linkgrpc.StaticTargets("a:1", "b:2")(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{"a:1", "b:2"}, got)

	got, err = linkgrpc.DNSTargets("localhost", "9000")(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, got)
	for _, a := range got {
		host, port, err := net.SplitHostPort(a)
		require.NoError(t, err, a)
		require.Equal(t, "9000", port)
		require.NotNil(t, net.ParseIP(host), "every target is an IP literal joined with the port: %s", a)
	}

	// RFC 6761: .invalid never resolves.
	_, err = linkgrpc.DNSTargets("no-such-host.invalid", "9000")(context.Background())
	require.Error(t, err)
}
