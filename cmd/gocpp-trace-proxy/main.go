// Command gocpp-trace-proxy is a transparent recording proxy for OCPP-J.
//
// Charge points connect to it at ws://<proxy>/<path>/<stationId>; it connects
// to the real CSMS at <upstream>/<path>/<stationId>, relays every message in
// both directions unchanged and writes each frame to an Open OCPP Trace v1.1
// JSONL file. See docs/trace-recording.md.
package main

import (
	"context"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/shiv3/gocpp/internal/octrace"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stderr, nil)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gocpp-trace-proxy:", err)
		os.Exit(1)
	}
}

// run serves until ctx is done. ready, if not nil, receives the listen address.
func run(ctx context.Context, args []string, logOut io.Writer, ready chan<- string) error {
	fs := flag.NewFlagSet("gocpp-trace-proxy", flag.ContinueOnError)
	listen := fs.String("listen", ":9000", "address stations connect to")
	upstream := fs.String("upstream", "", "CSMS base URL, ws:// or wss:// (the station's request path is appended)")
	out := fs.String("trace-output", "", "write all stations to this JSONL file")
	dir := fs.String("trace-dir", "", "write one <stationId>.jsonl per station in this directory")
	redact := fs.Bool("redact-idtags", false, "replace idTag / idToken values by stable pseudonyms in payload and raw")
	insecure := fs.Bool("upstream-insecure-skip-verify", false, "do not verify the upstream TLS certificate (off by default)")
	ca := fs.String("upstream-ca", "", "PEM file of extra CA certificates to trust for the upstream, besides the system roots")
	fs.SetOutput(logOut)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *upstream == "" {
		return errors.New("--upstream is required")
	}
	u, err := url.Parse(*upstream)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
		return fmt.Errorf("--upstream must be a ws:// or wss:// URL, got %q", *upstream)
	}
	var opts []octrace.Option
	if *redact {
		opts = append(opts, octrace.WithRedactor(octrace.NewRedactor()))
	}
	rec, err := newFileRecorder(*out, *dir, opts...)
	if err != nil {
		return err
	}
	client, err := newClient(*insecure, *ca)
	if err != nil {
		_ = rec.Close()
		return err
	}
	log := slog.New(slog.NewTextHandler(logOut, nil))
	p := &proxy{upstream: u, client: client, rec: rec, log: log}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		_ = rec.Close()
		return err
	}
	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	srv := &http.Server{Handler: p.Handler(), ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return baseCtx }}
	log.Info("listening", "addr", ln.Addr().String(), "upstream", u.Redacted(), "redactIdTags", *redact)
	if ready != nil {
		ready <- ln.Addr().String()
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err = <-errc:
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		cancelBase() // ends the relays of hijacked connections, which Shutdown does not track
		err = nil
	}
	p.active.Wait()
	if cerr := rec.Close(); cerr != nil && err == nil {
		err = cerr
	}
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

func addPEM(p *x509.CertPool, path string) error {
	pem, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !p.AppendCertsFromPEM(pem) {
		return fmt.Errorf("%s: no certificates", path)
	}
	return nil
}
