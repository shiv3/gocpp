package hosted

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/shiv3/gocpp/csms"
)

// A redial of a charge point id whose upgrade is still pending needs no slot,
// as a redial of a connected id does; another id is still refused at the limit.
func TestAdmitPendingSameIDNeedsNoSlot(t *testing.T) {
	in := &Instance{
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		prefix:     "/ocpp/",
		conns:      map[*csms.Conn]struct{}{},
		ids:        map[string]int{},
		pendingIDs: map[string]int{},
	}
	in.limit.Store(1)
	release := make(chan struct{})
	entered := make(chan struct{}, 4)
	h := in.admit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-release
	}))
	serve := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}

	first := make(chan int, 1)
	go func() { first <- serve("/ocpp/CP1").Code }()
	<-entered // CP1's first upgrade is pending and holds the only slot

	if got := serve("/ocpp/CP2").Code; got != http.StatusTooManyRequests {
		t.Fatalf("other id at the limit: %d, want 429", got)
	}
	second := make(chan int, 1)
	go func() { second <- serve("/ocpp/CP1").Code }()
	select {
	case <-entered:
	case code := <-second:
		t.Fatalf("same id while its upgrade is pending: %d, want admitted", code)
	}
	close(release)
	if c := <-first; c != http.StatusOK {
		t.Fatalf("first: %d", c)
	}
	if c := <-second; c != http.StatusOK {
		t.Fatalf("second: %d", c)
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.pending != 0 || len(in.pendingIDs) != 0 {
		t.Fatalf("pending %d, pendingIDs %v after both returned", in.pending, in.pendingIDs)
	}
}
