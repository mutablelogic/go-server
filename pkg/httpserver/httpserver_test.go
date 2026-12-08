package httpserver_test

import (
	"context"
	"errors"
	"io"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"testing"
	"time"

	// Packages
	websocket "github.com/coder/websocket"
	httpresponse "github.com/mutablelogic/go-server/pkg/httpresponse"
	httpserver "github.com/mutablelogic/go-server/pkg/httpserver"
	assert "github.com/stretchr/testify/assert"
)

///////////////////////////////////////////////////////////////////////////////
// HELPERS

// selfSignedPEM generates a self-signed cert + key in PEM format for
// testing. The certificate is valid for 1 hour for localhost / 127.0.0.1.
func selfSignedPEM(t *testing.T) (certPEM, keyPEM []byte) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}

	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})

	kb, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb})
	return
}

// expiredPEM generates a self-signed cert that expired yesterday.
func expiredPEM(t *testing.T) (certPEM, keyPEM []byte) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "expired"},
		NotBefore:    time.Now().Add(-48 * time.Hour),
		NotAfter:     time.Now().Add(-24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}

	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	kb, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb})
	return
}

///////////////////////////////////////////////////////////////////////////////
// TESTS - NEW

func Test_Server_001(t *testing.T) {
	assert := assert.New(t)

	t.Run("1", func(t *testing.T) {
		server, err := httpserver.New(":8080", nil)
		if assert.NoError(err) {
			assert.NotNil(server)
		}
	})
	t.Run("2", func(t *testing.T) {
		server, err := httpserver.New("", nil)
		if assert.NoError(err) {
			assert.NotNil(server)
		}
	})
	t.Run("3", func(t *testing.T) {
		server, err := httpserver.New("", &tls.Config{})
		if assert.NoError(err) {
			assert.NotNil(server)
		}
	})
}

///////////////////////////////////////////////////////////////////////////////
// TESTS - LISTEN ADDR

func Test_ListenAddr_001(t *testing.T) {
	assert := assert.New(t)

	// Empty string with no TLS → localhost:http
	addr := httpserver.ListenAddr("", false)
	assert.Equal("localhost:http", addr)
}

func Test_ListenAddr_002(t *testing.T) {
	assert := assert.New(t)

	// Empty string with TLS → localhost:https
	addr := httpserver.ListenAddr("", true)
	assert.Equal("localhost:https", addr)
}

func Test_ListenAddr_003(t *testing.T) {
	assert := assert.New(t)

	// Host without port → default port appended
	addr := httpserver.ListenAddr("myhost", false)
	assert.Equal("myhost:http", addr)
}

func Test_ListenAddr_004(t *testing.T) {
	assert := assert.New(t)

	// Host with port → used as-is
	addr := httpserver.ListenAddr("myhost:9090", false)
	assert.Equal("myhost:9090", addr)
}

func Test_ListenAddr_005(t *testing.T) {
	assert := assert.New(t)

	// Just :port → kept as-is
	addr := httpserver.ListenAddr(":3000", false)
	assert.Equal(":3000", addr)
}

///////////////////////////////////////////////////////////////////////////////
// TESTS - OPTIONS

func Test_Options_001(t *testing.T) {
	assert := assert.New(t)

	// WithReadTimeout applies
	s, err := httpserver.New(":0", nil, httpserver.WithReadTimeout(10*time.Second))
	assert.NoError(err)
	assert.NotNil(s)
}

func Test_Options_002(t *testing.T) {
	assert := assert.New(t)

	// WithWriteTimeout applies
	s, err := httpserver.New(":0", nil, httpserver.WithWriteTimeout(15*time.Second))
	assert.NoError(err)
	assert.NotNil(s)
}

func Test_Options_003(t *testing.T) {
	assert := assert.New(t)

	// WithIdleTimeout applies
	s, err := httpserver.New(":0", nil, httpserver.WithIdleTimeout(20*time.Second))
	assert.NoError(err)
	assert.NotNil(s)
}

func Test_Options_004(t *testing.T) {
	assert := assert.New(t)

	// Zero-value durations do not override defaults (no panic)
	s, err := httpserver.New(":0", nil,
		httpserver.WithReadTimeout(0),
		httpserver.WithWriteTimeout(0),
		httpserver.WithIdleTimeout(0),
		httpserver.WithShutdownTimeout(0),
	)
	assert.NoError(err)
	assert.NotNil(s)
}

func Test_Server_UsesCustomHandler(t *testing.T) {
	assert := assert.New(t)

	s, err := httpserver.New(":0", nil)
	if !assert.NoError(err) {
		return
	}

	s.SetHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if !assert.NoError(s.Listen()) {
		return
	}

	done := make(chan error, 1)
	go func() {
		done <- s.Run(ctx)
	}()

	resp, err := http.Get(s.URL().String())
	if assert.NoError(err) {
		defer resp.Body.Close()
		assert.Equal(http.StatusAccepted, resp.StatusCode)
	}

	cancel()
	assert.NoError(<-done)
}

func Test_Server_ShutdownTimeout(t *testing.T) {
	// A request which doesn't finish by the shutdown timeout, such as one
	// whose body stalls, has its connection closed, so its handler's read
	// returns an error
	assert := assert.New(t)
	s, err := httpserver.New("localhost:0", nil, httpserver.WithShutdownTimeout(100*time.Millisecond))
	if !assert.NoError(err) {
		return
	}
	reading := make(chan struct{})
	readErr := make(chan error, 1)
	s.SetHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 5)
		if _, err := io.ReadFull(r.Body, buf); err != nil {
			readErr <- err
			return
		}
		close(reading)
		_, err := io.ReadAll(r.Body)
		readErr <- err
	}))
	if !assert.NoError(s.Listen()) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()

	// A body which stalls after its start
	body, w := io.Pipe()
	defer w.Close()
	go w.Write([]byte("hello"))
	go func() {
		if resp, err := http.Post(s.URL().String(), "text/plain", body); err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-reading:
	case <-time.After(5 * time.Second):
		t.Fatal("handler didn't read the body")
	}

	// Shutting down waits for the timeout, then closes the connection, so
	// neither the handler's read nor Run returns before it
	start := time.Now()
	cancel()
	for range 2 {
		select {
		case err := <-readErr:
			assert.GreaterOrEqual(time.Since(start), 100*time.Millisecond, "read returned")
			assert.Error(err)
			assert.False(errors.Is(err, io.EOF))
			readErr = nil
		case err := <-done:
			assert.GreaterOrEqual(time.Since(start), 100*time.Millisecond, "Run returned")
			assert.NoError(err)
			done = nil
		case <-time.After(5 * time.Second):
			t.Fatal("the handler's read or Run didn't return")
		}
	}
}

///////////////////////////////////////////////////////////////////////////////
// TESTS - TLS CONFIG

func Test_TLSConfig_001(t *testing.T) {
	assert := assert.New(t)

	// Valid cert + key produces a tls.Config
	certPEM, keyPEM := selfSignedPEM(t)
	cfg, err := httpserver.TLSConfig("localhost", false, certPEM, keyPEM)
	assert.NoError(err)
	assert.NotNil(cfg)
	assert.Equal("localhost", cfg.ServerName)
	assert.Len(cfg.Certificates, 1)
}

func Test_TLSConfig_002(t *testing.T) {
	assert := assert.New(t)

	// Cert + key concatenated in a single slice
	certPEM, keyPEM := selfSignedPEM(t)
	combined := append(certPEM, keyPEM...)
	cfg, err := httpserver.TLSConfig("localhost", false, combined)
	assert.NoError(err)
	assert.NotNil(cfg)
	assert.Len(cfg.Certificates, 1)
}

func Test_TLSConfig_003(t *testing.T) {
	assert := assert.New(t)

	// Empty data returns error
	_, err := httpserver.TLSConfig("localhost", false, []byte{})
	assert.Error(err)
}

func Test_TLSConfig_004(t *testing.T) {
	assert := assert.New(t)

	// Invalid PEM returns error
	_, err := httpserver.TLSConfig("localhost", false, []byte("not pem data"))
	assert.Error(err)
}

func Test_TLSConfig_005(t *testing.T) {
	assert := assert.New(t)

	// Only cert, no key returns error
	certPEM, _ := selfSignedPEM(t)
	_, err := httpserver.TLSConfig("localhost", false, certPEM)
	assert.Error(err)
}

func Test_TLSConfig_006(t *testing.T) {
	assert := assert.New(t)

	// Only key, no cert returns error
	_, keyPEM := selfSignedPEM(t)
	_, err := httpserver.TLSConfig("localhost", false, keyPEM)
	assert.Error(err)
}

func Test_TLSConfig_007(t *testing.T) {
	assert := assert.New(t)

	// verify=true sets ClientAuth=RequireAndVerifyClientCert
	certPEM, keyPEM := selfSignedPEM(t)
	cfg, err := httpserver.TLSConfig("localhost", true, certPEM, keyPEM)
	assert.NoError(err)
	assert.Equal(tls.RequireAndVerifyClientCert, cfg.ClientAuth)
}

func Test_TLSConfig_008(t *testing.T) {
	assert := assert.New(t)

	// verify=false sets ClientAuth=NoClientCert
	certPEM, keyPEM := selfSignedPEM(t)
	cfg, err := httpserver.TLSConfig("localhost", false, certPEM, keyPEM)
	assert.NoError(err)
	assert.Equal(tls.NoClientCert, cfg.ClientAuth)
}

///////////////////////////////////////////////////////////////////////////////
// TESTS - VALIDATE CERT

func Test_ValidateCert_001(t *testing.T) {
	assert := assert.New(t)

	// Valid non-expired cert passes
	certPEM, keyPEM := selfSignedPEM(t)
	assert.NoError(httpserver.ValidateCert(certPEM, keyPEM))
}

func Test_ValidateCert_002(t *testing.T) {
	assert := assert.New(t)

	// Expired cert fails
	certPEM, keyPEM := expiredPEM(t)
	err := httpserver.ValidateCert(certPEM, keyPEM)
	assert.Error(err)
	assert.Contains(err.Error(), "expired")
}

func Test_ValidateCert_003(t *testing.T) {
	assert := assert.New(t)

	// Mismatched cert/key fails
	certPEM1, _ := selfSignedPEM(t)
	_, keyPEM2 := selfSignedPEM(t)
	err := httpserver.ValidateCert(certPEM1, keyPEM2)
	assert.Error(err)
}

func Test_ValidateCert_004(t *testing.T) {
	assert := assert.New(t)

	// Empty input fails
	err := httpserver.ValidateCert([]byte{}, []byte{})
	assert.Error(err)
}

func Test_ValidateCert_005(t *testing.T) {
	assert := assert.New(t)

	// Invalid PEM fails
	err := httpserver.ValidateCert([]byte("garbage"), []byte("garbage"))
	assert.Error(err)
}

///////////////////////////////////////////////////////////////////////////////
// TESTS - LISTEN + ADDR

func Test_Listen_001(t *testing.T) {
	assert := assert.New(t)

	// Listen on :0 succeeds and Addr returns a real port
	s, err := httpserver.New(":0", nil)
	assert.NoError(err)
	assert.NoError(s.Listen())

	addr := s.Addr()
	assert.NotEmpty(addr)
	assert.NotEqual(":0", addr, "expected resolved port")

	// The address should be parseable
	_, port, err := net.SplitHostPort(addr)
	assert.NoError(err)
	assert.NotEqual("0", port)
}

func Test_Listen_002(t *testing.T) {
	assert := assert.New(t)

	// Before Listen, Addr returns the configured address
	s, err := httpserver.New("localhost:9999", nil)
	assert.NoError(err)
	assert.Equal("localhost:9999", s.Addr())
}

func Test_URL_001(t *testing.T) {
	assert := assert.New(t)

	// Empty listen host should advertise localhost rather than a bare :port URL.
	s, err := httpserver.New(":8084", nil)
	assert.NoError(err)
	if assert.NotNil(s.URL()) {
		assert.Equal("http://localhost:8084/", s.URL().String())
	}
}

func Test_URL_002(t *testing.T) {
	assert := assert.New(t)

	// Wildcard listener addresses should advertise localhost for local development.
	s, err := httpserver.New(":0", nil)
	assert.NoError(err)
	assert.NoError(s.Listen())
	if assert.NotNil(s.URL()) {
		assert.Contains(s.URL().String(), "http://localhost:")
	}
}

///////////////////////////////////////////////////////////////////////////////
// TESTS - RUN

func Test_Run_001(t *testing.T) {
	assert := assert.New(t)

	// Run starts serving, responds to requests, and shuts down on cancel
	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("pong"))
	})

	s, err := httpserver.New(":0", nil)
	assert.NoError(err)
	s.Router().Handle("/ping", mux)
	assert.NoError(s.Listen())

	ctx, cancel := context.WithCancel(context.Background())

	// Run in background
	done := make(chan error, 1)
	go func() {
		done <- s.Run(ctx)
	}()

	// Give the server a moment to start
	time.Sleep(50 * time.Millisecond)

	// Make a request
	resp, err := http.Get("http://" + s.Addr() + "/ping")
	assert.NoError(err)
	assert.Equal(http.StatusOK, resp.StatusCode)
	resp.Body.Close()

	// Cancel and wait for clean shutdown
	cancel()
	err = <-done
	assert.NoError(err)
}

func Test_Run_002(t *testing.T) {
	assert := assert.New(t)

	// Run with TLS
	certPEM, keyPEM := selfSignedPEM(t)
	tlsCfg, err := httpserver.TLSConfig("localhost", false, certPEM, keyPEM)
	assert.NoError(err)

	mux := http.NewServeMux()
	mux.HandleFunc("/secure", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	s, err := httpserver.New(":0", tlsCfg)
	assert.NoError(err)
	s.Router().Handle("/secure", mux)
	assert.NoError(s.Listen())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- s.Run(ctx)
	}()

	time.Sleep(50 * time.Millisecond)

	// Use a client that skips cert verification
	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}
	resp, err := client.Get("https://" + s.Addr() + "/secure")
	assert.NoError(err)
	assert.Equal(http.StatusOK, resp.StatusCode)
	resp.Body.Close()

	cancel()
	err = <-done
	assert.NoError(err)
}

func Test_Run_003(t *testing.T) {
	assert := assert.New(t)

	// Immediate cancel still returns cleanly
	s, err := httpserver.New(":0", nil)
	assert.NoError(err)
	assert.NoError(s.Listen())

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel before Run

	err = s.Run(ctx)
	assert.NoError(err)
}

func Test_Run_004(t *testing.T) {
	// Shutting down closes a WebSocket as going away, without waiting for
	// the shutdown timeout, as http.Server.Shutdown doesn't close it
	assert := assert.New(t)
	s, err := httpserver.New(":0", nil, httpserver.WithShutdownTimeout(time.Minute))
	assert.NoError(err)
	s.Router().Handle("/ws", httpresponse.NewWebSocketHandler(func(_ *http.Request, ws httpresponse.WebSocket) error {
		for range ws.Recv() {
		}
		return nil
	}))
	assert.NoError(s.Listen())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- s.Run(ctx)
	}()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()
	conn, _, err := websocket.Dial(dialCtx, "ws://"+s.Addr()+"/ws", nil)
	if !assert.NoError(err) {
		cancel()
		<-done
		t.FailNow()
	}
	defer conn.CloseNow()

	start := time.Now()
	cancel()
	_, _, err = conn.Read(dialCtx)
	assert.Equal(websocket.StatusGoingAway, websocket.CloseStatus(err))
	select {
	case err := <-done:
		assert.NoError(err)
		assert.Less(time.Since(start), 5*time.Second)
	case <-time.After(10 * time.Second):
		t.Error("the server didn't stop")
	}
}
