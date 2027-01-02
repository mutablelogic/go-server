package httpresponse_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	// Packages
	websocket "github.com/coder/websocket"
	"github.com/mutablelogic/go-server/pkg/httpresponse"
	"github.com/mutablelogic/go-server/pkg/otel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const wsTimeout = 5 * time.Second

// wsServer returns the URL of a server of the handler
func wsServer(t *testing.T, handler http.Handler, config ...func(*http.Server)) string {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	for _, fn := range config {
		fn(server.Config)
	}
	server.Start()
	t.Cleanup(server.Close)
	return "ws" + strings.TrimPrefix(server.URL, "http")
}

// dial returns a client of the server, closed after the test
func dial(t *testing.T, url string, opts ...func(*websocket.DialOptions)) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wsTimeout)
	defer cancel()
	options := new(websocket.DialOptions)
	for _, fn := range opts {
		fn(options)
	}
	conn, _, err := websocket.Dial(ctx, url, options)
	require.NoError(t, err)
	t.Cleanup(func() { conn.CloseNow() })
	return conn
}

// closeStatus returns the code and reason the server closed the
// connection with, reading until it does
func closeStatus(t *testing.T, conn *websocket.Conn) (websocket.StatusCode, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wsTimeout)
	defer cancel()
	for {
		if _, _, err := conn.Read(ctx); err != nil {
			var ce websocket.CloseError
			if errors.As(err, &ce) {
				return ce.Code, ce.Reason
			}
			return -1, err.Error()
		}
	}
}

// echo sends each message back, until the client closes the connection
func echo(_ *http.Request, ws httpresponse.WebSocket) error {
	for message := range ws.Recv() {
		if err := ws.Send(message); err != nil {
			return err
		}
	}
	return nil
}

func Test_websocket_001(t *testing.T) {
	// Text and binary messages are received and sent, through middleware
	// which wraps the response writer
	assert := assert.New(t)
	handler := httpresponse.NewWebSocketHandler(echo)
	url := wsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(otel.NewResponseWriter(w), r)
	}))
	conn := dial(t, url)
	ctx, cancel := context.WithTimeout(context.Background(), wsTimeout)
	defer cancel()
	for _, message := range []struct {
		typ  websocket.MessageType
		data string
	}{
		{websocket.MessageText, `{"hello":"world"}`},
		{websocket.MessageBinary, "\x00\x01\x02"},
	} {
		require.NoError(t, conn.Write(ctx, message.typ, []byte(message.data)))
		typ, data, err := conn.Read(ctx)
		if assert.NoError(err) {
			assert.Equal(message.typ, typ)
			assert.Equal(message.data, string(data))
		}
	}
	assert.NoError(conn.Close(websocket.StatusNormalClosure, ""))
}

func Test_websocket_002(t *testing.T) {
	// The handler's error closes the connection, with the code 4000 plus its
	// HTTP status, or 1011 without one, and nil closes it normally
	assert := assert.New(t)
	for _, test := range []struct {
		err    error
		code   websocket.StatusCode
		reason string
	}{
		{nil, websocket.StatusNormalClosure, ""},
		{httpresponse.ErrNotFound.With("no such model"), 4404, "Not Found: no such model"},
		{httpresponse.ErrBadRequest, 4400, "Bad Request"},
		{errors.New("broken"), websocket.StatusInternalError, "broken"},
		{errors.New(strings.Repeat("é", 100)), websocket.StatusInternalError, strings.Repeat("é", 61)},
	} {
		url := wsServer(t, httpresponse.NewWebSocketHandler(func(*http.Request, httpresponse.WebSocket) error {
			return test.err
		}))
		code, reason := closeStatus(t, dial(t, url))
		assert.Equal(test.code, code, test.err)
		assert.Equal(test.reason, reason, test.err)
	}
}

func Test_websocket_003(t *testing.T) {
	// A request which isn't a WebSocket's is an error, and so is a
	// cross-origin one, unless its origin is allowed
	assert := assert.New(t)
	url := wsServer(t, httpresponse.NewWebSocketHandler(echo))
	resp, err := http.Get("http" + strings.TrimPrefix(url, "ws"))
	if assert.NoError(err) {
		resp.Body.Close()
		assert.GreaterOrEqual(resp.StatusCode, 400)
	}
	origin := func(o *websocket.DialOptions) {
		o.HTTPHeader = http.Header{"Origin": {"https://example.com"}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), wsTimeout)
	defer cancel()
	options := new(websocket.DialOptions)
	origin(options)
	_, resp, err = websocket.Dial(ctx, url, options)
	if assert.Error(err) && assert.NotNil(resp) {
		assert.Equal(http.StatusForbidden, resp.StatusCode)
	}
	for _, allowed := range []string{"*", "https://example.com"} {
		url := wsServer(t, httpresponse.NewWebSocketHandler(echo, httpresponse.WithWebSocketOrigin(allowed)))
		assert.NoError(dial(t, url, origin).Close(websocket.StatusNormalClosure, ""), allowed)
	}
}

func Test_websocket_004(t *testing.T) {
	// The connection outlasts the server's read and write timeouts
	assert := assert.New(t)
	url := wsServer(t, httpresponse.NewWebSocketHandler(echo), func(s *http.Server) {
		s.ReadTimeout, s.WriteTimeout = 100*time.Millisecond, 100*time.Millisecond
	})
	conn := dial(t, url)
	time.Sleep(300 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), wsTimeout)
	defer cancel()
	require.NoError(t, conn.Write(ctx, websocket.MessageText, []byte("still here")))
	_, data, err := conn.Read(ctx)
	if assert.NoError(err) {
		assert.Equal("still here", string(data))
	}
}

func Test_websocket_005(t *testing.T) {
	// The server's shutdown signal closes the connection as going away, and
	// cancels its context
	assert := assert.New(t)
	base, shutdown := httpresponse.WithShutdown(context.Background())
	started, done := make(chan struct{}), make(chan struct{})
	url := wsServer(t, httpresponse.NewWebSocketHandler(func(_ *http.Request, ws httpresponse.WebSocket) error {
		close(started)
		defer close(done)
		<-ws.(httpresponse.WebSocketConn).Context().Done()
		return nil
	}), func(s *http.Server) {
		s.BaseContext = func(net.Listener) context.Context { return base }
	})
	conn := dial(t, url)

	// The client connects before the handler has the WebSocket, and a shutdown
	// in between closes it without calling the handler
	select {
	case <-started:
	case <-time.After(wsTimeout):
		t.Fatal("the handler didn't start")
	}

	// Shutdown waits for the close handshake, which the client reads
	shutdownErr := make(chan error, 2)
	for range 2 {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), wsTimeout)
			defer cancel()
			shutdownErr <- shutdown(ctx)
		}()
	}
	code, reason := closeStatus(t, conn)
	assert.Equal(websocket.StatusGoingAway, code)
	assert.Equal("server is shutting down", reason)
	assert.NoError(<-shutdownErr)
	assert.NoError(<-shutdownErr)
	select {
	case <-done:
	case <-time.After(wsTimeout):
		t.Error("the handler didn't return")
	}

	// A WebSocket opened after shutdown is closed straight away
	code, _ = closeStatus(t, dial(t, url))
	assert.Equal(websocket.StatusGoingAway, code)
}

func Test_websocket_006(t *testing.T) {
	// A client which doesn't answer pings is closed, as its context is
	assert := assert.New(t)
	done := make(chan struct{})
	url := wsServer(t, httpresponse.NewWebSocketHandler(func(_ *http.Request, ws httpresponse.WebSocket) error {
		defer close(done)
		<-ws.(httpresponse.WebSocketConn).Context().Done()
		return nil
	}, httpresponse.WithWebSocketPing(50*time.Millisecond)))

	// The client doesn't read, so it doesn't answer
	dial(t, url)
	select {
	case <-done:
	case <-time.After(wsTimeout):
		assert.Fail("the connection wasn't closed")
	}
}

func Test_websocket_007(t *testing.T) {
	// A text message which isn't UTF-8 isn't sent, and options out of range
	// are errors
	assert := assert.New(t)
	sent := make(chan error, 1)
	url := wsServer(t, httpresponse.NewWebSocketHandler(func(_ *http.Request, ws httpresponse.WebSocket) error {
		sent <- ws.Send(httpresponse.WebSocketMessage{Data: []byte{0xff}})
		return nil
	}))
	dial(t, url)
	assert.ErrorIs(<-sent, httpresponse.ErrBadRequest)

	for _, opt := range []httpresponse.WebSocketOpt{
		httpresponse.WithWebSocketReadLimit(0),
		httpresponse.WithWebSocketPing(-time.Second),
	} {
		w := httptest.NewRecorder()
		_, err := httpresponse.NewWebSocket(w, httptest.NewRequest(http.MethodGet, "/", nil), opt)
		assert.ErrorIs(err, httpresponse.ErrBadRequest)
		assert.Equal(http.StatusBadRequest, w.Code)
	}
	_, err := httpresponse.NewWebSocket(nil, nil)
	assert.ErrorIs(err, httpresponse.ErrBadRequest)
}

func Test_websocket_008(t *testing.T) {
	// A message larger than the read limit closes the connection
	assert := assert.New(t)
	url := wsServer(t, httpresponse.NewWebSocketHandler(echo, httpresponse.WithWebSocketReadLimit(8)))
	conn := dial(t, url)
	ctx, cancel := context.WithTimeout(context.Background(), wsTimeout)
	defer cancel()
	_ = conn.Write(ctx, websocket.MessageBinary, make([]byte, 64))
	code, _ := closeStatus(t, conn)
	assert.Equal(websocket.StatusMessageTooBig, code)
}

func Test_websocket_009(t *testing.T) {
	// A handler which only sends isn't closed by pings, as the client's
	// pongs are read
	assert := assert.New(t)
	url := wsServer(t, httpresponse.NewWebSocketHandler(func(r *http.Request, ws httpresponse.WebSocket) error {
		for i := range 15 {
			if err := ws.Send(httpresponse.WebSocketMessage{Data: []byte{'a' + byte(i)}}); err != nil {
				return err
			}
			time.Sleep(20 * time.Millisecond)
		}
		return nil
	}, httpresponse.WithWebSocketPing(50*time.Millisecond)))

	conn := dial(t, url)
	ctx, cancel := context.WithTimeout(context.Background(), wsTimeout)
	defer cancel()
	for i := range 15 {
		_, data, err := conn.Read(ctx)
		if !assert.NoError(err) {
			return
		}
		assert.Equal(string([]byte{'a' + byte(i)}), string(data))
	}
	code, _ := closeStatus(t, conn)
	assert.Equal(websocket.StatusNormalClosure, code)
}

func Test_websocket_010(t *testing.T) {
	// Shutdown returns the context's error when a client doesn't answer the
	// close
	assert := assert.New(t)
	base, shutdown := httpresponse.WithShutdown(context.Background())
	started := make(chan struct{})
	url := wsServer(t, httpresponse.NewWebSocketHandler(func(_ *http.Request, ws httpresponse.WebSocket) error {
		close(started)
		<-ws.(httpresponse.WebSocketConn).Context().Done()
		return nil
	}), func(s *http.Server) {
		s.BaseContext = func(net.Listener) context.Context { return base }
	})

	// The client doesn't read, so it doesn't answer. Its dial returns once
	// the server has accepted it, which is before the server counts it, so
	// it waits until the handler runs, which is after
	dial(t, url)
	select {
	case <-started:
	case <-time.After(wsTimeout):
		t.Fatal("the WebSocket's handler didn't run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	assert.ErrorIs(shutdown(ctx), context.DeadlineExceeded)
}

func Test_websocket_011(t *testing.T) {
	// The origin of the request's context is allowed by default, and an
	// origin option replaces it
	assert := assert.New(t)
	origin := func(o *websocket.DialOptions) {
		o.HTTPHeader = http.Header{"Origin": {"https://example.com"}}
	}
	withOrigin := func(s *http.Server) {
		s.BaseContext = func(net.Listener) context.Context {
			return httpresponse.WithOrigin(context.Background(), "https://example.com")
		}
	}
	url := wsServer(t, httpresponse.NewWebSocketHandler(echo), withOrigin)
	assert.NoError(dial(t, url, origin).Close(websocket.StatusNormalClosure, ""))

	url = wsServer(t, httpresponse.NewWebSocketHandler(echo, httpresponse.WithWebSocketOrigin("")), withOrigin)
	ctx, cancel := context.WithTimeout(context.Background(), wsTimeout)
	defer cancel()
	options := new(websocket.DialOptions)
	origin(options)
	_, resp, err := websocket.Dial(ctx, url, options)
	if assert.Error(err) && assert.NotNil(resp) {
		assert.Equal(http.StatusForbidden, resp.StatusCode)
	}
}
