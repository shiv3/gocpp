package main

import (
	"context"
	"testing"

	"github.com/shiv3/gocpp/core/observability"
	"github.com/stretchr/testify/require"
)

func TestChainFrameObserversCallsEachNonNilInOrder(t *testing.T) {
	var got []string
	mk := func(s string) observability.FrameObserver {
		return func(context.Context, observability.FrameEvent) { got = append(got, s) }
	}
	chainFrameObservers(mk("tap"), nil, mk("trace"))(context.Background(), observability.FrameEvent{})
	require.Equal(t, []string{"tap", "trace"}, got)
}
