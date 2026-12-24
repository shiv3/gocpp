package routerredis

import "time"

const (
	defaultChannelPrefix  = "gocpp:router"
	defaultRequestTimeout = 30 * time.Second
	// defaultMaxConcurrent bounds the remote requests one instance serves at
	// the same time.
	defaultMaxConcurrent = 256
)

type config struct {
	channelPrefix  string
	requestTimeout time.Duration
	maxConcurrent  int
	newID          func() string
}

func defaultConfig() config {
	return config{
		channelPrefix:  defaultChannelPrefix,
		requestTimeout: defaultRequestTimeout,
		maxConcurrent:  defaultMaxConcurrent,
		newID:          randomID,
	}
}

// Option configures a Redis message router.
type Option func(*config)

// WithChannelPrefix sets the Redis channel prefix used for request and reply
// channels. The default is "gocpp:router".
func WithChannelPrefix(prefix string) Option {
	return func(c *config) {
		c.channelPrefix = prefix
	}
}

// WithRequestTimeout sets the maximum duration a CallRemote waits for the
// registry lookup, Redis subscribe/publish, and remote response. A zero or
// negative duration disables the router's timeout and relies only on ctx.
func WithRequestTimeout(timeout time.Duration) Option {
	return func(c *config) {
		c.requestTimeout = timeout
	}
}

// WithMaxConcurrentRequests bounds the remote requests ServeRemote runs at the
// same time (default 256). At the bound, ServeRemote stops reading the request
// channel until a running request finishes. n < 1 keeps the default.
func WithMaxConcurrentRequests(n int) Option {
	return func(c *config) {
		if n >= 1 {
			c.maxConcurrent = n
		}
	}
}

func withIDGenerator(fn func() string) Option {
	return func(c *config) {
		c.newID = fn
	}
}
