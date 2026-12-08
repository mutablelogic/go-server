package httpresponse

import (
	"context"
	"sync"
)

///////////////////////////////////////////////////////////////////////////////
// TYPES

// shutdownKey is the context key of a server's shutdown signal
type shutdownKey struct{}

// shutdownSignal tells a server's WebSockets that it's shutting down, and
// counts those which are open
type shutdownSignal struct {
	ch   chan struct{} // Closed when the server shuts down
	once sync.Once
	mu   sync.Mutex // Orders add with the close of ch
	wg   sync.WaitGroup
}

///////////////////////////////////////////////////////////////////////////////
// PUBLIC METHODS

// WithShutdown returns a context for a server's requests, and a function
// which shuts their WebSockets down. http.Server.Shutdown doesn't close or
// wait for connections a handler has taken over, so the function closes
// each WebSocket as going away, and waits for them to close, or for the
// context to be done, when it returns the context's error.
func WithShutdown(parent context.Context) (context.Context, func(context.Context) error) {
	s := &shutdownSignal{ch: make(chan struct{})}
	return context.WithValue(parent, shutdownKey{}, s), s.shutdown
}

///////////////////////////////////////////////////////////////////////////////
// PRIVATE METHODS

// signalFor returns the shutdown signal of a request's context, or nil
func signalFor(ctx context.Context) *shutdownSignal {
	s, _ := ctx.Value(shutdownKey{}).(*shutdownSignal)
	return s
}

// closing returns a channel which is closed when the server shuts down
func (s *shutdownSignal) closing() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.ch
}

// add counts an open WebSocket, or returns false when the server is
// shutting down
func (s *shutdownSignal) add() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.ch:
		return false
	default:
		s.wg.Add(1)
		return true
	}
}

// release counts a WebSocket which has closed
func (s *shutdownSignal) release() {
	if s != nil {
		s.wg.Done()
	}
}

// shutdown signals the WebSockets, and waits for them to close
func (s *shutdownSignal) shutdown(ctx context.Context) error {
	s.once.Do(func() {
		s.mu.Lock()
		close(s.ch)
		s.mu.Unlock()
	})
	closed := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(closed)
	}()
	select {
	case <-closed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
