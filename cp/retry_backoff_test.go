package cp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/shiv3/gocpp/cp"
	"github.com/stretchr/testify/require"
)

// With WithRetryBackOff, Run waits at least RetryBackOffWaitMinimum before the
// first reconnect attempt (OCPP 2.0.1 Part 4 §5.4). The default exponential
// back-off starts at 500 ms +-50%, below any such minimum.
func TestRun_RetryBackOffWaitsTheMinimum(t *testing.T) {
	var mu sync.Mutex
	var at []time.Time
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		at = append(at, time.Now())
		mu.Unlock()
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer ts.Close()
	client := cp.NewClient("CP_1", "ws"+ts.URL[len("http"):]+"/ocpp/CP_1", cp.WithSubProtocols("ocpp1.6"),
		cp.WithRetryBackOff(cp.RetryBackOff{WaitMinimum: 300 * time.Millisecond, RepeatTimes: 1}))
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	require.NoError(t, client.Run(ctx))

	mu.Lock()
	defer mu.Unlock()
	require.GreaterOrEqual(t, len(at), 3)
	require.GreaterOrEqual(t, at[1].Sub(at[0]), 300*time.Millisecond, "first wait: WaitMinimum")
	require.GreaterOrEqual(t, at[2].Sub(at[1]), 600*time.Millisecond, "second: doubled once")
}
