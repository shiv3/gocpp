package dispatcher

import "sync"

// bgTracker tracks the transient background goroutines of a connection (async
// calls and their callbacks, the OCPP keepalive loop, ping callbacks). bgWG
// tracks them; bgClosed (under bgMu) gates new ones so Add can never race
// Close's Wait. See goBG/enterBG.
type bgTracker struct {
	bgMu     sync.Mutex
	bgClosed bool
	bgWG     sync.WaitGroup
}

// enterBG registers a transient background goroutine (or timer callback) of the
// connection. It returns false once Close has begun draining, in which case the
// caller must not start. Every true must be paired with leaveBG.
func (c *Conn) enterBG() bool {
	c.bgMu.Lock()
	defer c.bgMu.Unlock()
	if c.bgClosed {
		return false
	}
	c.bgWG.Add(1)
	return true
}

func (c *Conn) leaveBG() { c.bgWG.Done() }

// goBG runs f on a new goroutine tracked by Close. It reports false, without
// starting f, when the connection is already draining.
func (c *Conn) goBG(f func()) bool {
	if !c.enterBG() {
		return false
	}
	go func() {
		defer c.leaveBG()
		f()
	}()
	return true
}
