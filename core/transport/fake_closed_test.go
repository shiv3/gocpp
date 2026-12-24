package transport_test

import (
	"context"
	"errors"
	"testing"

	"github.com/shiv3/gocpp/core/transport"
)

// After Close, Write and Read fail every time, even when the send buffer has
// room or an inbound message is queued (select used to pick one at random).
func TestFakeWSWriteAfterCloseAlwaysFails(t *testing.T) {
	ctx := context.Background()
	for i := 0; i < 200; i++ {
		f := transport.NewFakeWS("ocpp1.6")
		_ = f.Close(transport.StatusNormalClosure, "")
		if err := f.Write(ctx, []byte("x")); !errors.Is(err, transport.ErrFakeClosed) {
			t.Fatalf("iteration %d: Write after Close = %v, want ErrFakeClosed", i, err)
		}
	}
}

func TestFakeWSReadAfterCloseAlwaysFails(t *testing.T) {
	ctx := context.Background()
	for i := 0; i < 200; i++ {
		f := transport.NewFakeWS("ocpp1.6")
		f.Inject([]byte("queued"))
		_ = f.Close(transport.StatusNormalClosure, "")
		if _, err := f.Read(ctx); !errors.Is(err, transport.ErrFakeClosed) {
			t.Fatalf("iteration %d: Read after Close = %v, want ErrFakeClosed", i, err)
		}
	}
}
