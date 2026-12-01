package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestUpdateResolveMap checks that the keys are converted to lower case.
// It also checks the result that tells whether the map is changed.
func TestUpdateResolveMap(t *testing.T) {
	p := &proxy{}
	if p.getResolveMap() != nil {
		t.Fatal("the resolve map should not be loaded yet")
	}

	m := map[string]string{"ABC1234": "192.0.2.4", "XYZ5678": "192.0.2.5"}
	if !p.updateResolveMap(m) {
		t.Error("the first update should be a change")
	}
	if expected := map[string]string{"abc1234": "192.0.2.4", "xyz5678": "192.0.2.5"}; !maps.Equal(p.getResolveMap(), expected) {
		t.Errorf("expected %v, got %v", expected, p.getResolveMap())
	}

	if p.updateResolveMap(maps.Clone(m)) {
		t.Error("the same content should not be a change")
	}
	m["ABC1234"] = "192.0.2.6"
	if !p.updateResolveMap(m) {
		t.Error("a different address should be a change")
	}

	// An empty map is regarded as loaded.
	p = &proxy{}
	if !p.updateResolveMap(map[string]string{}) || p.getResolveMap() == nil {
		t.Error("an empty map should be loaded")
	}
}

func TestLookupKey(t *testing.T) {
	cases := []struct {
		name     string
		host     string
		expected string
	}{
		{name: "LowerCase", host: "abc1234.bmc.example.com", expected: "abc1234"},
		{name: "UpperCase", host: "ABC1234.bmc.example.com", expected: "abc1234"},
		{name: "MixedCase", host: "Xyz5678.bmc.example.com", expected: "xyz5678"},
		{name: "WithPort", host: "abc1234.bmc.example.com:5900", expected: "abc1234"},
		{name: "SingleLabelWithPort", host: "localhost:8443", expected: "localhost"},
		// Only the first label is used.
		{name: "SerialNotInFirstLabel", host: "bmc.abc1234.example.com", expected: "bmc"},
		{name: "Empty", host: "", expected: ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if key := lookupKey(c.host); key != c.expected {
				t.Errorf("expected %q, got %q", c.expected, key)
			}
		})
	}
}

func TestLookupBMCAddress(t *testing.T) {
	// The keys are serials in upper case, as written by update-resolve-map.
	p := &proxy{}
	p.updateResolveMap(map[string]string{
		"ABC1234": "192.0.2.1",
		"XYZ5678": "192.0.2.2",
	})

	cases := []struct {
		name     string
		key      string
		expected string // empty if not found
	}{
		{name: "Found", key: "abc1234", expected: "192.0.2.1"},
		{name: "FoundAnother", key: "xyz5678", expected: "192.0.2.2"},
		{name: "NotExist", key: "notexist"},
		{name: "Empty", key: ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			address, found := p.lookupBMCAddress(c.key)
			if address != c.expected || found != (c.expected != "") {
				t.Errorf("expected %q, got (%q, %v)", c.expected, address, found)
			}
		})
	}

	t.Run("NotLoaded", func(t *testing.T) {
		if _, found := (&proxy{}).lookupBMCAddress("abc1234"); found {
			t.Error("nothing should be found before the resolve map is loaded")
		}
	})
}

// The tests of the tunnel are written in the same steps:
//  1. Start a tunnel with a backend handler by startTunnel.
//  2. Send a request to the tunnel.
//  3. Check the status code in the access log by expectAccessLogStatus.

// TestTunnel checks that requests are forwarded to the BMC address in the resolve map.
// Requests for unknown hosts must not be forwarded.
func TestTunnel(t *testing.T) {
	// The query contains ";", which ReverseProxy removes by default.
	const path = "/foo?a=1;b=2"

	cases := []struct {
		name           string
		host           string
		expectedStatus int
		expectedBody   string
		forwarded      bool
	}{
		{
			name:           "KnownHost",
			host:           knownHost,
			expectedStatus: http.StatusOK,
			expectedBody:   knownHost + " " + path,
			forwarded:      true,
		},
		{
			name:           "UnknownHost",
			host:           "unknown.bmc.example.com",
			expectedStatus: http.StatusNotFound,
			expectedBody:   "unknown host\n",
			forwarded:      false,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// 1. The backend returns the host and the URI of the request.
			var forwarded atomic.Bool
			tunnel, logBuf := startTunnel(t, func(w http.ResponseWriter, r *http.Request) {
				forwarded.Store(true)
				fmt.Fprintf(w, "%s %s", r.Host, r.URL.RequestURI()) //nolint:errcheck
			})

			// 2. Send a request.
			resp, err := tunnel.Client().Do(newTunnelRequest(t.Context(), t, tunnel, c.host, path))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close() //nolint:errcheck
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != c.expectedStatus || string(body) != c.expectedBody {
				t.Errorf("expected %d %q, got %d %q", c.expectedStatus, c.expectedBody, resp.StatusCode, body)
			}
			if forwarded.Load() != c.forwarded {
				t.Errorf("expected forwarded=%v, got %v", c.forwarded, forwarded.Load())
			}

			// 3. Check the access log.
			expectAccessLogStatus(t, logBuf, c.expectedStatus)
		})
	}
}

// TestTunnelUpgrade checks that a protocol upgrade, e.g. to WebSocket, is proxied.
// It also checks that the access log records 101.
// ReverseProxy writes the 101 response to the hijacked connection, not via WriteHeader.
func TestTunnelUpgrade(t *testing.T) {
	// upgradeToEchoHeaders is the end of the headers to switch to "echo".
	// "echo" is a protocol only for the test.
	const upgradeToEchoHeaders = "Connection: Upgrade\r\nUpgrade: echo\r\n\r\n"

	// 1. The backend switches to the echo protocol, and sends back a line it receives.
	// It is like a BMC switching to WebSocket for the virtual console.
	tunnel, logBuf := startTunnel(t, func(w http.ResponseWriter, r *http.Request) {
		conn, brw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close() //nolint:errcheck

		_, _ = brw.WriteString("HTTP/1.1 101 Switching Protocols\r\n" + upgradeToEchoHeaders)
		_ = brw.Flush()
		line, _ := brw.ReadString('\n')
		_, _ = brw.WriteString(line)
		_ = brw.Flush()
	})

	// 2. Send a raw request instead of using http.Client.
	// After the upgrade, the same connection is used for the echo protocol, which is not HTTP.
	conn, err := net.Dial("tcp", tunnel.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close() //nolint:errcheck
	br := bufio.NewReader(conn)
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: " + knownHost + "\r\n" + upgradeToEchoHeaders)); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected 101, got %d", resp.StatusCode)
	}
	// Data is relayed in both directions.
	if _, err := conn.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	if line, err := br.ReadString('\n'); err != nil || line != "hello\n" {
		t.Errorf("unexpected echo: %q, %v", line, err)
	}

	// 3. Check the access log.
	// It is written after the upgraded connection is closed.
	conn.Close() //nolint:errcheck
	expectAccessLogStatus(t, logBuf, http.StatusSwitchingProtocols)
}

// TestTunnelAborted checks the access log of requests aborted by the client or the backend.
// Before the headers are sent, ReverseProxy calls the ErrorHandler.
// After that, ReverseProxy panics with http.ErrAbortHandler.
// A request canceled by the client must not be logged as a proxy error.
func TestTunnelAborted(t *testing.T) {
	cases := []struct {
		name           string
		clientCancel   bool // false if the backend aborts
		afterHeaders   bool
		expectedStatus int
	}{
		{name: "ClientCanceledBeforeHeaders", clientCancel: true, afterHeaders: false, expectedStatus: statusClientClosedRequest},
		{name: "ClientCanceledAfterHeaders", clientCancel: true, afterHeaders: true, expectedStatus: statusClientClosedRequest},
		{name: "BackendAbortedBeforeHeaders", clientCancel: false, afterHeaders: false, expectedStatus: http.StatusBadGateway},
		{name: "BackendAbortedAfterHeaders", clientCancel: false, afterHeaders: true, expectedStatus: http.StatusBadGateway},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// 1. The backend waits until the request is aborted.
			// It sends the headers first if afterHeaders is true.
			received := make(chan struct{})
			backendAbort := make(chan struct{})
			tunnel, logBuf := startTunnel(t, func(w http.ResponseWriter, r *http.Request) {
				if c.afterHeaders {
					// Without Content-Length, ReverseProxy flushes the headers to the client immediately.
					w.Write([]byte("partial"))            //nolint:errcheck
					http.NewResponseController(w).Flush() //nolint:errcheck
				}
				close(received)
				select {
				case <-r.Context().Done():
				case <-backendAbort:
					panic(http.ErrAbortHandler)
				}
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			abort := func() {
				if c.clientCancel {
					cancel()
				} else {
					close(backendAbort)
				}
			}

			// 2. Send a request, and abort it.
			// The response is not checked. Only the access log matters.
			req := newTunnelRequest(ctx, t, tunnel, knownHost, "/")
			if c.afterHeaders {
				// Abort after Do returns, i.e. after the client receives the headers.
				resp, err := tunnel.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				abort()
				io.ReadAll(resp.Body) //nolint:errcheck
				resp.Body.Close()     //nolint:errcheck
			} else {
				// Do blocks until the abort. So abort in another goroutine after the backend receives the request.
				go func() {
					<-received
					abort()
				}()
				if resp, err := tunnel.Client().Do(req); err == nil {
					resp.Body.Close() //nolint:errcheck
				}
			}

			// 3. Check the access log.
			expectAccessLogStatus(t, logBuf, c.expectedStatus)
			if c.clientCancel && bytes.Contains(logBuf.Bytes(), []byte(`"msg":"proxy error"`)) {
				t.Errorf("a request canceled by the client should not be logged as a proxy error\n%s", logBuf.Bytes())
			}
		})
	}
}

// Helpers for the tests of the tunnel.

// knownHost is a host in the resolve map of the tunnel started by startTunnel.
const knownHost = "abc1234.bmc.example.com"

// startTunnel starts a TLS server as a BMC with the backend handler, and a tunnel to it.
// The resolve map of the tunnel points the serial in knownHost to the BMC.
// It also replaces the default slog logger during the test by captureLog, and returns the buffer of the logs.
func startTunnel(t *testing.T, backend http.HandlerFunc) (*httptest.Server, *syncBuffer) {
	t.Helper()
	bmc := httptest.NewTLSServer(backend)
	t.Cleanup(bmc.Close)
	logBuf := captureLog(t)

	p := &proxy{}
	p.updateResolveMap(map[string]string{"ABC1234": "127.0.0.1"})
	tunnel := httptest.NewServer(p.tunnelHandler(uint16(bmc.Listener.Addr().(*net.TCPAddr).Port)))
	t.Cleanup(tunnel.Close)
	return tunnel, logBuf
}

// newTunnelRequest creates a GET request to the tunnel with the host and the path.
func newTunnelRequest(ctx context.Context, t *testing.T, tunnel *httptest.Server, host, path string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tunnel.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	return req
}

// captureLog makes slog write JSON logs to the returned buffer during the test.
func captureLog(t *testing.T) *syncBuffer {
	t.Helper()
	buf := &syncBuffer{}
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(orig) })
	return buf
}

// expectAccessLogStatus waits for an access log in the buffer, and checks its status code.
// The access log is written after the handler returns, e.g. after an upgraded connection is closed.
func expectAccessLogStatus(t *testing.T, buf *syncBuffer, expected int) {
	t.Helper()
	for range 100 {
		for line := range bytes.SplitSeq(buf.Bytes(), []byte("\n")) {
			var entry struct {
				Msg    string `json:"msg"`
				Status int    `json:"http_status_code"`
			}
			if json.Unmarshal(line, &entry) == nil && entry.Msg == "access" {
				if entry.Status != expected {
					t.Errorf("expected the access log with status %d, got %d\n%s", expected, entry.Status, buf.Bytes())
				}
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("no access log is written\n%s", buf.Bytes())
}

// syncBuffer is a bytes.Buffer safe for concurrent writes from the logger.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.buf.Bytes())
}
