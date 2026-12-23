package main

import (
	"testing"

	"github.com/shiv3/gocpp/core/storage"
	"github.com/stretchr/testify/require"
)

// The default scrape targets are the leases' metrics addresses: the admin
// listener (label "admin") serves /admin/ and pprof, not /metrics.
func TestLeaseMetricsTargets(t *testing.T) {
	gws := []storage.GatewayInfo{
		{ID: "a", Labels: map[string]string{"admin": "a.gw:9101", "metrics": "a.gw:9102"}},
		{ID: "b", Labels: map[string]string{"admin": "b.gw:9101"}},
		{ID: "c", Labels: map[string]string{"metrics": "c.gw:9102"}},
	}
	require.Equal(t, []string{"http://a.gw:9102/metrics", "http://c.gw:9102/metrics"}, leaseMetricsTargets(gws))
	require.Empty(t, leaseMetricsTargets(gws[1:2]))
}
