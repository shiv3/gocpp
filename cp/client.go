// Package cp implements the OCPP Charge Point (client) side.
package cp

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/core/clock"
	"github.com/shiv3/gocpp/core/dispatcher"
	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/core/schema"
	"github.com/shiv3/gocpp/core/transport"
)

// Client is an OCPP charge point.
type Client struct {
	id  string
	url string
	cfg clientConfig
	reg *dispatcher.HandlerRegistry

	mu    sync.RWMutex
	conn  *dispatcher.Conn
	queue *outboundQueue

	// Run-time settings (SetHeartbeatInterval, SetPingInterval), read by every
	// connection; hbChanged is closed and replaced on each heartbeat change.
	hbInterval   atomic.Int64
	pingInterval atomic.Int64
	hbMu         sync.Mutex
	hbChanged    chan struct{}
	hbConn       *dispatcher.Conn // the connection whose heartbeat loop runs

	// retry is the OCPP reconnect schedule (WithRetryBackOff, SetRetryBackOff);
	// nil means the exponential back-off of WithReconnectBackoff.
	retry atomic.Pointer[RetryBackOff]
}

// NewClient creates a charge point client. Call Connect or Run to establish.
func NewClient(cpID, csmsURL string, opts ...Option) *Client {
	cfg := defaultClientConfig()
	for _, o := range opts {
		o.apply(&cfg)
	}
	warnSchemaModeWithoutRegistry(cfg.dispatcher.Logger, cfg.registry, cfg.dispatcher.SchemaMode)
	if cfg.registry != nil && !cfg.timeEncoding.IsZero() {
		cfg.dispatcher.OutboundTransform = func(version ocppj.Version, action, kind string, payload []byte) ([]byte, error) {
			v, ok := cfg.registry.Lookup(string(version), action, kind)
			if !ok {
				return payload, nil
			}
			return v.EncodeTimes(payload, cfg.timeEncoding)
		}
	}
	if cfg.registry != nil && cfg.dispatcher.SchemaMode != dispatcher.SchemaModeOff {
		if cfg.dispatcher.SchemaMode == dispatcher.SchemaModeLenient {
			cfg.dispatcher.SchemaValidateLenient = func(version ocppj.Version, action, kind string, payload []byte) ([]byte, []string, error) {
				v, ok := cfg.registry.Lookup(string(version), action, kind)
				if !ok {
					return payload, nil, nil
				}
				return v.ValidateLenientWith(payload, schema.LenientOptions{TimeLocation: cfg.lenientTimeLocation, OCPPGo: cfg.ocppGoValidation})
			}
		} else {
			cfg.dispatcher.SchemaValidate = func(version ocppj.Version, action, kind string, payload []byte) error {
				v, ok := cfg.registry.Lookup(string(version), action, kind)
				if !ok {
					return nil
				}
				return v.Validate(payload)
			}
		}
	}
	client := &Client{
		id:  cpID,
		url: csmsURL,
		cfg: cfg,
		reg: dispatcher.NewHandlerRegistry(),
	}
	if cfg.offlineQueueCapacity > 0 {
		client.queue = newOutboundQueue(cfg.offlineQueueCapacity, cfg.dispatcher.CallTimeout, cfg.retryInFlight, cfg.dispatcher.Clock)
	}
	client.hbInterval.Store(int64(cfg.heartbeatInterval))
	client.pingInterval.Store(int64(cfg.dispatcher.PingInterval))
	client.hbChanged = make(chan struct{})
	if cfg.retryBackOff != nil {
		client.retry.Store(cfg.retryBackOff)
	}
	return client
}

// Clock is the clock the client runs on (WithClock), the wall clock by default.
func (c *Client) Clock() clock.Clock { return clock.Or(c.cfg.dispatcher.Clock) }

// SetHeartbeatInterval changes the interval of the automatic Heartbeat
// (WithHeartbeatInterval) at run time, for the current connection and every
// later one; d <= 0 stops it. A station applies the interval of an accepted
// BootNotificationResponse this way (OCPP 2.0.1 Part 2 B01.FR.04; OCPP 1.6
// §4.2 BootNotification: "the interval"), or a later change of
// HeartbeatInterval. The next Heartbeat is sent d after the call.
func (c *Client) SetHeartbeatInterval(d time.Duration) {
	c.hbInterval.Store(int64(d))
	c.hbMu.Lock()
	close(c.hbChanged)
	c.hbChanged = make(chan struct{})
	c.hbMu.Unlock()
	if conn := c.current(); conn != nil && conn.Context().Err() == nil {
		c.startHeartbeat(conn)
	}
}

// SetPingInterval changes the WebSocket ping interval (WithWebSocketPingInterval)
// at run time, for the current connection and every later one; d <= 0 stops
// the client's pings (OCPP 2.0.1 Part 4 §8.4 and OCPP-J 1.6 §7:
// WebSocketPingInterval is writable, 0 disables client pings). Keep d below the
// read timeout (WithWebSocketReadTimeout) unless the CSMS pings, or an idle link
// is closed.
func (c *Client) SetPingInterval(d time.Duration) {
	c.pingInterval.Store(int64(d))
	if conn := c.current(); conn != nil {
		conn.SetPingInterval(d)
	}
}

func (c *Client) heartbeatChanged() <-chan struct{} {
	c.hbMu.Lock()
	defer c.hbMu.Unlock()
	return c.hbChanged
}

// Connect establishes a single connection (no auto-reconnect).
func (c *Client) Connect(ctx context.Context) error {
	_, err := c.connect(ctx, false, true)
	return err
}

// connect dials, starts and publishes a new connection and returns it. Callers
// must use the returned connection rather than re-reading c.current(): Close
// (also from the OnConnect callback) may already have cleared it.
func (c *Client) connect(ctx context.Context, reconnected, watch bool) (*dispatcher.Conn, error) {
	var dconn *dispatcher.Conn
	opts := c.cfg.dialOptions()
	opts.OnPingReceived = func(context.Context, []byte) bool {
		if dconn != nil {
			dconn.NoteActivity()
		}
		return true
	}
	opts.OnPongReceived = func(context.Context, []byte) {
		if dconn != nil {
			dconn.NoteActivity()
		}
	}
	wsConn, resp, err := websocket.Dial(ctx, c.url, opts)
	if err != nil {
		return nil, newHandshakeError(resp, err)
	}
	if wsConn.Subprotocol() == "" {
		_ = wsConn.Close(websocket.StatusProtocolError, "no common subprotocol")
		return nil, ocppj.ErrVersionMismatch
	}
	ws := transport.NewCoderWSWithLimit(wsConn, c.cfg.dispatcher.MaxMessageSize)
	dcfg := c.cfg.dispatcher
	ping := time.Duration(c.pingInterval.Load())
	dcfg.PingInterval = ping
	dconn = dispatcher.NewConn(c.id, ws, dcfg, c.reg)
	dconn.Start(context.Background())
	c.startHeartbeat(dconn)
	c.handleConnected(dconn, reconnected)
	// Settings changed while this connection was being set up.
	if now := time.Duration(c.pingInterval.Load()); now != ping {
		dconn.SetPingInterval(now)
	}
	c.startHeartbeat(dconn)
	if watch {
		go c.watchConn(dconn)
	}
	return dconn, nil
}

// startHeartbeat starts the Heartbeat loop for dconn when an interval is set;
// SetHeartbeatInterval starts it later otherwise.
// Idempotent: it starts at most one loop per connection.
func (c *Client) startHeartbeat(dconn *dispatcher.Conn) {
	c.hbMu.Lock()
	start := c.hbInterval.Load() > 0 && c.hbConn != dconn
	if start {
		c.hbConn = dconn
	}
	c.hbMu.Unlock()
	if start {
		go c.heartbeatLoop(dconn)
	}
}

// heartbeatLoop sends Heartbeat on dconn every hbInterval, following
// SetHeartbeatInterval, until the connection ends or the interval becomes 0.
func (c *Client) heartbeatLoop(dconn *dispatcher.Conn) {
	ctx := dconn.Context()
	for {
		changed := c.heartbeatChanged()
		d := time.Duration(c.hbInterval.Load())
		if d <= 0 {
			c.hbMu.Lock()
			if c.hbInterval.Load() <= 0 { // re-read: a concurrent Set may have stored a new interval
				if c.hbConn == dconn {
					c.hbConn = nil
				}
				c.hbMu.Unlock()
				return
			}
			c.hbMu.Unlock()
			continue
		}
		if !c.heartbeatEvery(ctx, dconn, d, changed) {
			return
		}
	}
}

// heartbeatEvery sends Heartbeat every d until changed is closed (true) or the
// connection ends (false).
func (c *Client) heartbeatEvery(ctx context.Context, dconn *dispatcher.Conn, d time.Duration, changed <-chan struct{}) bool {
	t := clock.Or(c.cfg.dispatcher.Clock).NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-changed:
			return true
		case <-t.C():
			if _, err := dispatcher.DoCall(ctx, dconn, "Heartbeat", []byte("{}")); err != nil && ctx.Err() == nil {
				c.cfg.dispatcher.Logger.WarnContext(ctx, "heartbeat failed", "err", err)
			}
		}
	}
}

func (c *clientConfig) dialOptions() *websocket.DialOptions {
	opts := &websocket.DialOptions{
		Subprotocols:    c.subProtocols,
		CompressionMode: c.compressionMode.Coder(),
	}
	if c.httpHeader != nil {
		opts.HTTPHeader = c.httpHeader.Clone()
	}
	if c.basicAuthUser != "" || c.basicAuthPass != "" {
		if opts.HTTPHeader == nil {
			opts.HTTPHeader = make(http.Header)
		}
		token := base64.StdEncoding.EncodeToString([]byte(c.basicAuthUser + ":" + c.basicAuthPass))
		opts.HTTPHeader.Set("Authorization", "Basic "+token)
	}
	if c.tlsConfig != nil {
		// Same settings as the dial without a TLS config (proxy from the
		// environment, dial and TLS handshake timeouts), with c.tlsConfig.
		tr := defaultTransport()
		tr.TLSClientConfig = c.tlsConfig
		opts.HTTPClient = &http.Client{Transport: tr}
	}
	return opts
}

// defaultTransport is a copy of http.DefaultTransport, or a transport with
// its settings when DefaultTransport was replaced by another RoundTripper.
func defaultTransport() *http.Transport {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		return t.Clone()
	}
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

// IsConnected reports whether a live connection exists.
func (c *Client) IsConnected() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.conn != nil && c.conn.Context().Err() == nil
}

// NegotiatedProtocol returns the subprotocol chosen during the handshake.
func (c *Client) NegotiatedProtocol() string {
	conn := c.current()
	if conn == nil {
		return ""
	}
	return conn.Subprotocol()
}

// Close tears down the current connection.
func (c *Client) Close() {
	c.mu.Lock()
	conn := c.conn
	c.conn = nil
	c.mu.Unlock()
	if c.queue != nil {
		c.queue.setConn(nil)
	}
	if conn != nil {
		_ = conn.Close(nil)
	}
	if c.queue != nil {
		c.queue.close(ocppj.ErrConnClosed)
	}
}

func (c *Client) current() *dispatcher.Conn {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.conn
}

func (c *Client) publishConn(conn *dispatcher.Conn) {
	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()
	if c.queue != nil {
		c.queue.setConn(conn)
	}
}

func (c *Client) handleConnected(conn *dispatcher.Conn, reconnected bool) {
	c.publishConn(conn)
	if c.cfg.onConnect != nil {
		c.cfg.onConnect()
	}
	if reconnected && c.cfg.onReconnect != nil {
		c.cfg.onReconnect()
	}
}

func (c *Client) handleDisconnected(conn *dispatcher.Conn, err error) {
	if err == nil {
		err = ocppj.ErrConnClosed
	}
	c.clearConn(conn)
	if c.cfg.onDisconnect != nil {
		c.cfg.onDisconnect(err)
	}
}

func (c *Client) watchConn(conn *dispatcher.Conn) {
	<-conn.Context().Done()
	c.handleDisconnected(conn, context.Cause(conn.Context()))
}

func (c *Client) clearConn(conn *dispatcher.Conn) {
	c.mu.Lock()
	if c.conn == conn {
		c.conn = nil
		if c.queue != nil {
			c.queue.setConn(nil)
		}
	}
	c.mu.Unlock()
}

func (c *Client) queueLen() int {
	if c.queue == nil {
		return 0
	}
	return c.queue.len()
}

// Run connects and maintains the connection with exponential backoff until ctx is
// cancelled. In-flight calls fail on disconnect (OCPP has no idempotency guarantee).
// It never gives up on its own unless WithReconnectBackoff set a finite
// maxElapsed, in which case it returns the last connect error once that much
// time has passed without a successful connection.
func (c *Client) Run(ctx context.Context) error {
	return c.run(ctx, c.newBackOff())
}

// newBackOff builds the reconnect schedule. The library default for
// MaxElapsedTime is 15 minutes, which would silently end Run for a charge point
// that has been up longer than that; we default to unlimited instead.
func (c *Client) newBackOff() backoff.BackOff {
	if c.retry.Load() != nil {
		return &retrySchedule{cfg: &c.retry}
	}
	bo := backoff.NewExponentialBackOff()
	if c.cfg.reconnectInitial > 0 {
		bo.InitialInterval = c.cfg.reconnectInitial
	}
	if c.cfg.reconnectMax > 0 {
		bo.MaxInterval = c.cfg.reconnectMax
	}
	bo.MaxElapsedTime = c.cfg.reconnectMaxElapsed // 0 = never stop
	bo.Reset()
	return bo
}

func (c *Client) run(ctx context.Context, bo backoff.BackOff) error {
	if c.queue != nil {
		defer c.queue.close(context.Canceled)
	}
	reconnect := false
	for {
		connected, err := c.connectAndServe(ctx, reconnect)
		if connected {
			reconnect = true
			// A successful connection restarts the schedule (and the elapsed
			// budget) so the next drop begins again from the initial interval.
			bo.Reset()
		}
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return nil
		}
		delay := bo.NextBackOff()
		if delay == backoff.Stop {
			return err
		}
		wait := clock.Or(c.cfg.dispatcher.Clock).NewTimer(delay)
		select {
		case <-wait.C():
		case <-ctx.Done():
			wait.Stop()
			return nil
		}
	}
}

func (c *Client) connectAndServe(ctx context.Context, reconnected bool) (bool, error) {
	conn, err := c.connect(ctx, reconnected, false)
	if err != nil {
		return false, err
	}
	select {
	case <-conn.Context().Done():
		err := context.Cause(conn.Context())
		_ = conn.Close(nil)
		c.handleDisconnected(conn, err)
		return true, err
	case <-ctx.Done():
		_ = conn.Close(nil)
		c.handleDisconnected(conn, context.Canceled)
		return true, context.Canceled
	}
}
