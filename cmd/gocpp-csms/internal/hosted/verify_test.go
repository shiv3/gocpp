package hosted

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func privateRegistry(t *testing.T) (*Registry, string) {
	t.Helper()
	r, err := Open("")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SetMode(ModePrivate); err != nil {
		t.Fatal(err)
	}
	_, pw, err := r.Register("CP1", "x")
	if err != nil {
		t.Fatal(err)
	}
	return r, pw
}

// A charge point that reconnects with the password it was verified with
// does not pay the bcrypt cost again; a rotated password invalidates that.
func TestVerifyReconnectSkipsHashing(t *testing.T) {
	r, pw := privateRegistry(t)
	var hashes atomic.Int32
	old := compareHash
	compareHash = func(h, p []byte) error { hashes.Add(1); return bcrypt.CompareHashAndPassword(h, p) }
	t.Cleanup(func() { compareHash = old })

	for range 5 {
		if !r.Verify("CP1", pw) {
			t.Fatal("good password refused")
		}
	}
	if n := hashes.Load(); n != 1 {
		t.Fatalf("%d bcrypt comparisons for 5 verifications, want 1", n)
	}
	if r.Verify("CP1", pw+"x") || r.Verify("CP2", pw) {
		t.Fatal("wrong password or id accepted")
	}
	_, rotated, err := r.Rotate("CP1")
	if err != nil {
		t.Fatal(err)
	}
	if r.Verify("CP1", pw) {
		t.Fatal("old password accepted after rotation")
	}
	if !r.Verify("CP1", rotated) {
		t.Fatal("rotated password refused")
	}
	if err := r.Delete("CP1"); err != nil {
		t.Fatal(err)
	}
	if r.Verify("CP1", rotated) {
		t.Fatal("deleted charge point accepted")
	}
}

// Failed attempts (which always hash) run a bounded number at a time, so a
// flood of wrong passwords cannot take every core.
func TestVerifyBoundsConcurrentHashing(t *testing.T) {
	r, _ := privateRegistry(t)
	var running, peak atomic.Int32
	old := compareHash
	compareHash = func(h, p []byte) error {
		n := running.Add(1)
		for {
			m := peak.Load()
			if n <= m || peak.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		running.Add(-1)
		return bcrypt.ErrMismatchedHashAndPassword
	}
	t.Cleanup(func() { compareHash = old })

	var wg sync.WaitGroup
	for range 4 * maxConcurrentHashes {
		wg.Go(func() { r.Verify("CP1", "wrong") })
	}
	wg.Wait()
	if p := peak.Load(); p > int32(maxConcurrentHashes) {
		t.Fatalf("peak %d concurrent bcrypt comparisons, want at most %d", p, maxConcurrentHashes)
	}
}
