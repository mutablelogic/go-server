package httpresponse

import (
	"context"
	"sync"
)

///////////////////////////////////////////////////////////////////////////////
// TYPES

// shutdownKey is the context key of a server's shutdown signal
type shutdownKey struct{}

///////////////////////////////////////////////////////////////////////////////
// PUBLIC METHODS

// WithShutdown returns a context for a server's requests, and a function
// which signals that the server is shutting down. http.Server.Shutdown
// doesn't close or wait for connections a handler has taken over, such as
// a WebSocket's, so a WebSocket closes itself, as going away, when it's
// signalled. The function can be called more than once.
func WithShutdown(parent context.Context) (context.Context, func()) {
	ch := make(chan struct{})
	var once sync.Once
	return context.WithValue(parent, shutdownKey{}, ch), func() {
		once.Do(func() { close(ch) })
	}
}

///////////////////////////////////////////////////////////////////////////////
// PRIVATE METHODS

// shuttingDown returns a channel which is closed when the server shuts
// down, or nil when the context has no shutdown signal
func shuttingDown(ctx context.Context) <-chan struct{} {
	ch, _ := ctx.Value(shutdownKey{}).(chan struct{})
	return ch
}
