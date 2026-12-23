package cmd

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shiv3/gocpp/csms"
	v16msg "github.com/shiv3/gocpp/v16/messages"
	v16p "github.com/shiv3/gocpp/v16/profiles"
	"github.com/stretchr/testify/require"
)

func TestRoot_HasRunCommand(t *testing.T) {
	root := Root()
	require.Equal(t, "gocpp-sim", root.Name())
	_, _, err := root.Find([]string{"run"})
	require.NoError(t, err)
}

func writeScenario(t *testing.T, url string, actions ...string) string {
	t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, "version: \"1.6\"\ncpId: CP_SIM\ncsmsUrl: %q\nsteps:\n", url)
	for _, a := range actions {
		fmt.Fprintf(&b, "  - action: %s\n    payload: {chargePointVendor: Acme, chargePointModel: M1}\n", a)
	}
	path := filepath.Join(t.TempDir(), "scenario.yaml")
	require.NoError(t, os.WriteFile(path, []byte(b.String()), 0o600))
	return path
}

func bootOnlyCSMS(t *testing.T) string {
	t.Helper()
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"))
	require.NoError(t, csms.On(srv, v16p.BootNotification, func(ctx context.Context, c *csms.Conn, req v16msg.BootNotificationRequest) (v16msg.BootNotificationResponse, error) {
		return v16msg.BootNotificationResponse{Status: v16msg.RegistrationStatusAccepted, CurrentTime: time.Now(), Interval: 300}, nil
	}))
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return "ws" + ts.URL[len("http"):] + "/ocpp/"
}

func runRoot(t *testing.T, scenario string) (string, error) {
	t.Helper()
	root := Root()
	var out strings.Builder
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"run", "-s", scenario})
	err := root.Execute()
	return out.String(), err
}

func TestRun_AllStepsSucceed_ReturnsNil(t *testing.T) {
	out, err := runRoot(t, writeScenario(t, bootOnlyCSMS(t), "BootNotification"))
	require.NoError(t, err)
	require.Contains(t, out, "BootNotification: ")
	require.NotContains(t, out, "ERROR")
}

func TestRun_FailedStep_ReturnsError(t *testing.T) {
	// The CSMS has no handler for Heartbeat, so it answers a CALLERROR.
	out, err := runRoot(t, writeScenario(t, bootOnlyCSMS(t), "BootNotification", "Heartbeat"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "1 of 2 steps failed")
	require.Contains(t, out, "Heartbeat: ERROR")
	require.NotContains(t, out, "Usage:")
}
