package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/internal/octrace"
)

const maxMessage = 4 << 20

// recorder is where the proxy sends frames.
type recorder interface {
	Record(octrace.Frame) error
	Close() error
}

type proxy struct {
	upstream *url.URL
	client   *http.Client
	rec      recorder
	log      *slog.Logger
	active   sync.WaitGroup // running relays; hijacked connections are not tracked by http.Server
}

// Handler accepts station connections at <anything>/<stationId> and relays
// them to the upstream CSMS at <upstream path>/<same path>.
func (p *proxy) Handler() http.Handler { return http.HandlerFunc(p.serve) }

func (p *proxy) target(r *http.Request) string {
	u := *p.upstream
	u.Path = strings.TrimRight(p.upstream.Path, "/") + r.URL.Path
	u.RawPath = ""
	u.RawQuery = r.URL.RawQuery
	return u.String()
}

func stationID(r *http.Request) string {
	id := path.Base(strings.TrimRight(r.URL.Path, "/"))
	if id == "." || id == "/" {
		return ""
	}
	return id
}

func requestedSubprotocols(r *http.Request) []string {
	var out []string
	for _, h := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, s := range strings.Split(h, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func (p *proxy) serve(w http.ResponseWriter, r *http.Request) {
	p.active.Add(1)
	defer p.active.Done()
	id := stationID(r)
	if id == "" {
		http.Error(w, "station id missing from path", http.StatusNotFound)
		return
	}
	log := p.log.With("station", id)

	// Dial upstream first: the subprotocol the CSMS picks is the one the
	// station must be offered, and a refused upgrade (401, 404, ...) is passed
	// back to the station as is.
	hdr := http.Header{}
	if a := r.Header.Get("Authorization"); a != "" {
		hdr.Set("Authorization", a) // forwarded, never recorded
	}
	var upC, downC atomic.Pointer[websocket.Conn]
	up, resp, err := websocket.Dial(r.Context(), p.target(r), &websocket.DialOptions{
		Subprotocols:   requestedSubprotocols(r),
		HTTPHeader:     hdr,
		HTTPClient:     p.client,
		OnPingReceived: relayPings(downC.Load),
	})
	if err != nil {
		log.Warn("upstream dial failed", "err", err)
		if resp != nil && resp.StatusCode >= 400 {
			if v := resp.Header.Get("WWW-Authenticate"); v != "" {
				w.Header().Set("WWW-Authenticate", v)
			}
			http.Error(w, "upstream refused the connection", resp.StatusCode)
			return
		}
		http.Error(w, "upstream unreachable", http.StatusBadGateway)
		return
	}
	upC.Store(up)
	up.SetReadLimit(maxMessage)
	sub := up.Subprotocol()

	var subs []string
	if sub != "" {
		subs = []string{sub}
	}
	down, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: subs, OnPingReceived: relayPings(upC.Load)})
	if err != nil {
		log.Warn("station accept failed", "err", err)
		_ = up.CloseNow()
		return
	}
	downC.Store(down)
	down.SetReadLimit(maxMessage)
	log.Info("relaying", "subprotocol", sub)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer cancel()
		p.pump(ctx, log, id, sub, down, up, octrace.CPToCSMS)
	}()
	go func() {
		defer wg.Done()
		defer cancel()
		p.pump(ctx, log, id, sub, up, down, octrace.CSMSToCP)
	}()
	wg.Wait()
	_ = down.CloseNow()
	_ = up.CloseNow()
	log.Info("closed")
}

// pump copies messages from src to dst, recording each before forwarding it so
// a result can never be written ahead of the call it answers. When src ends,
// the close is mirrored to dst (same status code and reason when it was a
// close frame, an abrupt drop otherwise).
func (p *proxy) pump(ctx context.Context, log *slog.Logger, id, sub string, src, dst *websocket.Conn, dir octrace.Direction) {
	for {
		typ, data, err := src.Read(ctx)
		if err != nil {
			var ce websocket.CloseError
			if errors.As(err, &ce) {
				log.Info("peer closed", "direction", dir, "code", int(ce.Code), "reason", ce.Reason)
				_ = dst.Close(mirrorCode(ce.Code), ce.Reason)
			} else {
				if ctx.Err() == nil {
					log.Info("connection lost", "direction", dir, "err", err)
				}
				_ = dst.CloseNow()
			}
			return
		}
		if rerr := p.rec.Record(octrace.Frame{
			Time: time.Now(), StationID: id, Version: sub, Direction: dir, Raw: data,
			Binary: typ == websocket.MessageBinary,
		}); rerr != nil {
			log.Error("trace write failed", "err", rerr)
		}
		if err := dst.Write(ctx, typ, data); err != nil {
			if ctx.Err() == nil {
				log.Info("forward failed", "direction", dir, "err", err)
			}
			_ = src.CloseNow()
			return
		}
	}
}

// mirrorCode maps a received close code to one that may be sent: 1005, 1006
// and 1015 are reserved for local use only.
func mirrorCode(c websocket.StatusCode) websocket.StatusCode {
	switch c {
	case websocket.StatusNoStatusRcvd, websocket.StatusAbnormalClosure, websocket.StatusTLSHandshake:
		return websocket.StatusNormalClosure
	}
	return c
}

// relayPings turns each ping received on one leg into a ping on the other, so
// a keepalive that only the station sends still reaches the CSMS. Each leg
// answers the pings it receives itself; payloads are not carried over.
func relayPings(other func() *websocket.Conn) func(context.Context, []byte) bool {
	return func(context.Context, []byte) bool {
		if c := other(); c != nil {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = c.Ping(ctx)
			}()
		}
		return true
	}
}

// fileRecorder writes one file, or one file per station in a directory.
type fileRecorder struct {
	mu      sync.Mutex
	single  *octrace.Writer
	dir     string
	opts    []octrace.Option
	writers map[string]*octrace.Writer
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func newFileRecorder(file, dir string, opts ...octrace.Option) (*fileRecorder, error) {
	r := &fileRecorder{dir: dir, opts: opts, writers: map[string]*octrace.Writer{}}
	switch {
	case file != "" && dir != "":
		return nil, errors.New("use either --trace-output or --trace-dir, not both")
	case file != "":
		w, err := octrace.OpenFile(file, opts...)
		if err != nil {
			return nil, err
		}
		r.single = w
	case dir != "":
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("one of --trace-output or --trace-dir is required")
	}
	return r, nil
}

func (r *fileRecorder) Record(f octrace.Frame) error {
	if r.single != nil {
		return r.single.Record(f)
	}
	r.mu.Lock()
	w := r.writers[f.StationID]
	if w == nil {
		name := unsafeName.ReplaceAllString(f.StationID, "_")
		var err error
		w, err = octrace.OpenFile(filepath.Join(r.dir, name+".jsonl"), r.opts...)
		if err != nil {
			r.mu.Unlock()
			return fmt.Errorf("open trace file for %q: %w", f.StationID, err)
		}
		r.writers[f.StationID] = w
	}
	r.mu.Unlock()
	return w.Record(f)
}

func (r *fileRecorder) Close() error {
	var first error
	if r.single != nil {
		first = r.single.Close()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, w := range r.writers {
		if err := w.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func newClient(insecure bool, caFile string) (*http.Client, error) {
	tc := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecure} //nolint:gosec // opt-in flag, off by default
	if caFile != "" {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if err := addPEM(pool, caFile); err != nil {
			return nil, err
		}
		tc.RootCAs = pool
	}
	return &http.Client{Transport: &http.Transport{TLSClientConfig: tc, Proxy: http.ProxyFromEnvironment}}, nil
}
