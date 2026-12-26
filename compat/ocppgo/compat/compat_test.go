// Copyright (c) the gocpp authors. Licensed under the MIT License (LICENSE.gocpp).

package compat_test

import (
	"os"
	"testing"
	"time"

	"github.com/lorenzodonini/ocpp-go/compat"
	"github.com/lorenzodonini/ocpp-go/ocppj"
	"github.com/lorenzodonini/ocpp-go/ws"
)

func TestRuntimeSelection(t *testing.T) {
	legacy := os.Getenv("OCPPGO_COMPAT_RUNTIME") == "legacy"
	s := ocppj.NewServer(ws.NewServer(), nil, nil)
	want := "gocpp"
	if legacy {
		want = "legacy"
	}
	if got := compat.Runtime(s); got != want {
		t.Fatalf("runtime %q, want %q", got, want)
	}
	if ok := compat.SetCallTimeout(s, time.Second); ok == legacy {
		t.Fatalf("SetCallTimeout = %v", ok)
	}
	// An application that injects its own dispatcher keeps ocpp-go's code.
	d := ocppj.NewDefaultServerDispatcher(ocppj.NewFIFOQueueMap(0))
	injected := ocppj.NewServer(ws.NewServer(), d, nil)
	if os.Getenv("OCPPGO_COMPAT_RUNTIME") == "" && compat.Runtime(injected) != "legacy" {
		t.Fatal("an injected dispatcher must select the original runtime")
	}
}

// AllowGocppRuntime opts one injected dispatcher in, leaving other injected
// dispatchers on the original code, unless the environment decides.
func TestAllowGocppRuntime(t *testing.T) {
	env := os.Getenv("OCPPGO_COMPAT_RUNTIME")
	optedIn := ocppj.NewDefaultServerDispatcher(ocppj.NewFIFOQueueMap(0))
	if compat.AllowGocppRuntime(optedIn) != optedIn {
		t.Fatal("AllowGocppRuntime must return its argument")
	}
	plain := ocppj.NewDefaultServerDispatcher(ocppj.NewFIFOQueueMap(0))
	got := compat.Runtime(ocppj.NewServer(ws.NewServer(), optedIn, nil))
	other := compat.Runtime(ocppj.NewServer(ws.NewServer(), plain, nil))
	switch env {
	case "legacy":
		if got != "legacy" || other != "legacy" {
			t.Fatalf("legacy must win: %q %q", got, other)
		}
	case "gocpp":
		if got != "gocpp" || other != "gocpp" {
			t.Fatalf("env gocpp: %q %q", got, other)
		}
	default:
		if got != "gocpp" || other != "legacy" {
			t.Fatalf("opted in %q (want gocpp), plain %q (want legacy)", got, other)
		}
	}
	if compat.AllowGocppRuntime(nil) != nil {
		t.Fatal("nil must pass through")
	}
}
