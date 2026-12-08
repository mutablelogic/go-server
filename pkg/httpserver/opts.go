package httpserver

import (
	"time"
)

////////////////////////////////////////////////////////////////////////////////
// TYPES

type opt struct {
	r time.Duration
	w time.Duration
	i time.Duration
	s time.Duration
}

type Opt func(*opt) error

////////////////////////////////////////////////////////////////////////////////
// LIFECYCLE

func apply(opts ...Opt) (*opt, error) {
	o := new(opt)
	o.r = defaultReadTimeout
	o.w = defaultWriteTimeout
	o.i = defaultIdleTimeout
	o.s = defaultShutdownTimeout
	for _, opt := range opts {
		if err := opt(o); err != nil {
			return nil, err
		}
	}
	return o, nil
}

////////////////////////////////////////////////////////////////////////////////
// OPTIONS

// Set the read timeout for the HTTP server
func WithReadTimeout(v time.Duration) Opt {
	return func(o *opt) error {
		if v > 0 {
			o.r = v
		}
		return nil
	}
}

// Set the write timeout for the HTTP server
func WithWriteTimeout(v time.Duration) Opt {
	return func(o *opt) error {
		if v > 0 {
			o.w = v
		}
		return nil
	}
}

// Set the idle timeout for keep-alive connections
func WithIdleTimeout(v time.Duration) Opt {
	return func(o *opt) error {
		if v > 0 {
			o.i = v
		}
		return nil
	}
}

// Set how long shutting down waits for requests to finish, after which
// their connections are closed. A duration of zero or less is ignored, and
// leaves the timeout as it is, which is 30 seconds by default.
func WithShutdownTimeout(v time.Duration) Opt {
	return func(o *opt) error {
		if v > 0 {
			o.s = v
		}
		return nil
	}
}
