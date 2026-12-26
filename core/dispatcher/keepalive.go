package dispatcher

import (
	"context"
	"fmt"
	"time"

	"github.com/shiv3/gocpp/core/clock"
)

const defaultPongWait = 60 * time.Second

// StartKeepalive runs fn every interval until the connection context is done.
// interval <= 0 disables it. Used by csms/cp to send OCPP Heartbeat messages.
// Call it after Start. The loop is a tracked background goroutine, so Close
// waits for it; on a connection that is already closing it does nothing.
func (c *Conn) StartKeepalive(interval time.Duration, fn func(context.Context)) {
	if interval <= 0 {
		return
	}
	c.goBG(func() {
		t := c.clk.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-c.ctx.Done():
				return
			case <-t.C():
				fn(c.ctx)
			}
		}
	})
}

// startReadWatchdog cancels the connection if no inbound frame (data, ping, or
// pong) arrives within cfg.ReadTimeout. ReadTimeout <= 0 disables it.
//
// It is a single time.AfterFunc timer, not a goroutine: inbound frames only
// store a timestamp (NoteActivity). When the timer fires it compares the idle
// time with the timeout and either cancels the connection or re-arms for the
// remaining time, so the cost per frame is two atomic stores.
func (c *Conn) startReadWatchdog() {
	rt := c.cfg.ReadTimeout
	if rt <= 0 {
		return
	}
	c.tmu.Lock()
	defer c.tmu.Unlock()
	c.wdTimer = c.clk.AfterFunc(rt, func() {
		c.tmu.Lock()
		defer c.tmu.Unlock()
		if c.timersStopped || c.ctx.Err() != nil {
			return
		}
		idle := clock.Since(c.clk, c.clkBase) - time.Duration(c.recvMono.Load())
		if idle >= rt {
			c.cancel(fmt.Errorf("%w after %s", errReadIdle, rt))
			return
		}
		c.wdTimer.Reset(rt - idle)
	})
}

// startWebSocketPing sends a WebSocket ping every cfg.PingInterval (counted from
// the end of the previous ping). A time.AfterFunc callback runs each ping, so a
// goroutine exists only while a pong is awaited; a ping that gets no pong within
// PongWait, or fails, cancels the connection. SetPingInterval changes the
// interval later.
func (c *Conn) startWebSocketPing() {
	c.tmu.Lock()
	defer c.tmu.Unlock()
	c.pingEvery = c.cfg.PingInterval
	if c.pingEvery <= 0 {
		return
	}
	c.pingTimer = c.clk.AfterFunc(c.pingEvery, c.pingOnce)
}

// SetPingInterval changes the WebSocket ping interval of a running connection;
// d <= 0 stops sending pings (OCPP 2.0.1 Part 4 §8.4 and OCPP-J 1.6 §7:
// WebSocketPingInterval is writable and 0 disables client pings). The next ping
// is sent d after the call, or d after the pong of a ping in flight. A no-op
// after teardown.
func (c *Conn) SetPingInterval(d time.Duration) {
	c.tmu.Lock()
	defer c.tmu.Unlock()
	if c.timersStopped || c.ctx.Err() != nil {
		return
	}
	c.pingEvery = d
	switch {
	case d <= 0:
		if c.pingTimer != nil {
			c.pingTimer.Stop()
		}
	case c.pingTimer == nil:
		c.pingTimer = c.clk.AfterFunc(d, c.pingOnce)
	case !c.pingInFlight:
		c.pingTimer.Reset(d)
	}
}

// pingOnce is the ping timer's callback.
func (c *Conn) pingOnce() {
	// Register as in flight so Close can wait for this callback.
	if !c.enterBG() {
		return
	}
	defer c.leaveBG()
	c.tmu.Lock()
	stopped := c.timersStopped || c.ctx.Err() != nil || c.pingEvery <= 0
	if !stopped {
		c.pingInFlight = true
	}
	c.tmu.Unlock()
	if stopped {
		return
	}
	pongWait := c.cfg.PongWait
	if pongWait <= 0 {
		pongWait = defaultPongWait
	}

	pctx, cancel := context.WithTimeout(c.ctx, pongWait)
	pingStart := time.Now()
	c.lastSent.Store(c.clk.Now().UnixNano())
	err := c.ws.Ping(pctx)
	cancel()
	c.tmu.Lock()
	c.pingInFlight = false
	c.tmu.Unlock()
	if err != nil {
		if c.ctx.Err() == nil {
			c.cancel(fmt.Errorf("ping: %w", err))
		}
		return
	}
	if m, ok := c.cfg.Metrics.(connectionMetricsHook); ok {
		m.PingLatency(string(c.version), time.Since(pingStart))
	}
	c.tmu.Lock()
	defer c.tmu.Unlock()
	if !c.timersStopped && c.ctx.Err() == nil && c.pingEvery > 0 {
		c.pingTimer.Reset(c.pingEvery)
	}
}

// stopTimers stops the keepalive timers. A ping callback already running ends
// promptly (its context is the connection's) and is awaited by Close through the
// background tracker. Called first thing in teardown.
func (c *Conn) stopTimers() {
	c.tmu.Lock()
	c.timersStopped = true
	if c.wdTimer != nil {
		c.wdTimer.Stop()
	}
	if c.pingTimer != nil {
		c.pingTimer.Stop()
	}
	if t := c.wTimer.Load(); t != nil {
		t.Stop()
	}
	c.tmu.Unlock()
}
