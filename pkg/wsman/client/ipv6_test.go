/*********************************************************************
 * Copyright (c) Intel Corporation 2026
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

package client

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"
)

var targetHostTests = []struct {
	name     string
	target   string
	hostname string
}{
	{"IPv4", "192.168.1.5", "192.168.1.5"},
	{"hostname", "amt.example.com", "amt.example.com"},
	{"IPv6", "fd00::5", "fd00::5"},
	{"bracketed IPv6", "[fd00::5]", "fd00::5"},
	{"IPv6 loopback", "::1", "::1"},
	{"link-local IPv6 with zone", "fe80::5%eth0", "fe80::5%eth0"},
	{"bracketed link-local IPv6 with zone", "[fe80::5%eth0]", "fe80::5%eth0"},
}

func TestNewWsman_TargetHost(t *testing.T) {
	for _, tt := range targetHostTests {
		for _, useTLS := range []bool{false, true} {
			port := NonTLSPort
			if useTLS {
				port = TLSPort
			}

			t.Run(tt.name, func(t *testing.T) {
				c := NewWsman(Parameters{Target: tt.target, UseTLS: useTLS})

				u, err := url.Parse(c.endpoint)
				if err != nil {
					t.Fatalf("endpoint %q does not parse: %v", c.endpoint, err)
				}

				if u.Hostname() != tt.hostname || u.Port() != port || u.Path != WSManPath {
					t.Errorf("endpoint %q: got host %q port %q path %q, want %q %q %q",
						c.endpoint, u.Hostname(), u.Port(), u.Path, tt.hostname, port, WSManPath)
				}

				want := net.JoinHostPort(tt.hostname, port)
				if c.hostKey != want {
					t.Errorf("hostKey = %q, want %q", c.hostKey, want)
				}
			})
		}
	}
}

// readSignalConn signals on reading each time Read is entered.
type readSignalConn struct {
	net.Conn
	reading chan struct{}
}

func (c readSignalConn) Read(b []byte) (int, error) {
	c.reading <- struct{}{}

	return c.Conn.Read(b)
}

func TestTargetCloseUnblocksReceive(t *testing.T) {
	t.Parallel()

	server, client := net.Pipe()

	t.Cleanup(func() { _ = server.Close() })

	conn := readSignalConn{Conn: client, reading: make(chan struct{}, 1)}
	target := NewWsmanTCP(Parameters{Target: "127.0.0.1", Connection: conn})
	received := make(chan error, 1)

	go func() {
		_, err := target.Receive()
		received <- err
	}()

	select {
	case <-conn.reading:
	case <-time.After(time.Second):
		t.Fatal("Receive() never entered Read")
	}

	if err := target.CloseConnection(); err != nil {
		t.Fatalf("CloseConnection() error = %v", err)
	}

	select {
	case err := <-received:
		if err == nil {
			t.Fatal("Receive() returned without an error after close")
		}
	case <-time.After(time.Second):
		t.Fatal("Receive() remained blocked after CloseConnection")
	}
}

func TestNewWsmanTCP_TargetHost(t *testing.T) {
	for _, tt := range targetHostTests {
		for _, useTLS := range []bool{false, true} {
			port := RedirectionNonTLSPort
			if useTLS {
				port = RedirectionTLSPort
			}

			t.Run(tt.name, func(t *testing.T) {
				c := NewWsmanTCP(Parameters{Target: tt.target, UseTLS: useTLS})

				host, gotPort, err := net.SplitHostPort(c.endpoint)
				if err != nil {
					t.Fatalf("endpoint %q is not a dialable host:port: %v", c.endpoint, err)
				}

				if host != tt.hostname || gotPort != port {
					t.Errorf("endpoint %q: got host %q port %q, want %q %q", c.endpoint, host, gotPort, tt.hostname, port)
				}
			})
		}
	}
}

func TestNewWsman_PostReachesIPv6Server(t *testing.T) {
	ln, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback not available: %v", err)
	}

	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<ok/>"))
	}))
	ts.Listener.Close()
	ts.Listener = ln
	ts.Start()

	defer ts.Close()

	const wantHost = "::1"

	c := NewWsman(Parameters{Target: "::1", Username: "admin", Password: "P@ssw0rd"})

	// NewWsman always targets the AMT port; repoint only the port at the test server.
	_, port, _ := net.SplitHostPort(ln.Addr().String())

	u, err := url.Parse(c.endpoint)
	if err != nil || u.Hostname() != wantHost {
		t.Fatalf("endpoint %q does not name host %q (err %v)", c.endpoint, wantHost, err)
	}

	u.Host = net.JoinHostPort(u.Hostname(), port)
	c.endpoint = u.String()

	resp, err := c.Post("<msg/>")
	if err != nil {
		t.Fatalf("Post to IPv6 target failed: %v", err)
	}

	if string(resp) != "<ok/>" {
		t.Errorf("unexpected response %q", resp)
	}
}

// loopbackZone returns the index of the system's loopback interface as an
// IPv6 zone. Its name differs per OS ("lo", "lo0", "Loopback Pseudo-Interface 1").
func loopbackZone(t *testing.T) string {
	t.Helper()

	ifaces, err := net.Interfaces()
	if err != nil {
		t.Skipf("cannot list interfaces: %v", err)
	}

	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagLoopback != 0 && ifi.Flags&net.FlagUp != 0 {
			return strconv.Itoa(ifi.Index)
		}
	}

	t.Skip("no loopback interface")

	return ""
}

func TestClient_GetServerCertificate_IPv6WithZone(t *testing.T) {
	zone := loopbackZone(t)

	ln, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback not available: %v", err)
	}

	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	ts.Listener.Close()
	ts.Listener = ln
	ts.StartTLS()

	defer ts.Close()

	wantHost := "::1%" + zone

	c := NewWsman(Parameters{Target: wantHost, UseTLS: true, SelfSignedAllowed: true})

	_, port, _ := net.SplitHostPort(ln.Addr().String())

	u, err := url.Parse(c.endpoint)
	if err != nil || u.Hostname() != wantHost {
		t.Fatalf("endpoint %q does not name host %q (err %v)", c.endpoint, wantHost, err)
	}

	u.Host = net.JoinHostPort(u.Hostname(), port)
	c.endpoint = u.String()

	cert, err := c.GetServerCertificate()
	if err != nil {
		t.Fatalf("GetServerCertificate on zoned IPv6 target failed: %v", err)
	}

	if cert == nil || len(cert.Certificate) == 0 {
		t.Fatal("no certificate returned")
	}
}

func TestEndpointHostPort_UnescapesZone(t *testing.T) {
	c := NewWsman(Parameters{Target: "fe80::5%eth0", UseTLS: true})

	got, err := endpointHostPort(c.endpoint)
	if err != nil {
		t.Fatalf("endpointHostPort(%q): %v", c.endpoint, err)
	}

	if want := "[fe80::5%eth0]:16993"; got != want {
		t.Errorf("endpointHostPort(%q) = %q, want %q", c.endpoint, got, want)
	}
}
