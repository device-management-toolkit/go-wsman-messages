/*********************************************************************
 * Copyright (c) Intel Corporation 2023
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

package client

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	// defaultBufferPoolSize controls the per-Receive temporary buffer size used to read from the socket.
	// Larger values reduce syscalls and fragmentation for KVM streaming payloads.
	defaultBufferPoolSize = 64 * 1024

	// tcpSocketBufferSize sets OS-level socket read/write buffer hints for throughput.
	tcpSocketBufferSize = 256 * 1024

	// defaultKeepAlive configures TCP keepalive probe interval on the dialer.
	defaultKeepAlive = 30 * time.Second
)

// targetHostPort joins a device address and port into a dialable host:port.
func targetHostPort(target, port string) string {
	host := strings.TrimSuffix(strings.TrimPrefix(target, "["), "]")

	return net.JoinHostPort(host, port)
}

func NewWsmanTCP(cp Parameters) *Target {
	port := RedirectionNonTLSPort
	if cp.UseTLS {
		port = RedirectionTLSPort
	}

	return &Target{
		endpoint:           targetHostPort(cp.Target, port),
		username:           cp.Username,
		password:           cp.Password,
		useDigest:          cp.UseDigest,
		logAMTMessages:     cp.LogAMTMessages,
		challenge:          &AuthChallenge{},
		UseTLS:             cp.UseTLS,
		InsecureSkipVerify: cp.SelfSignedAllowed,
		PinnedCert:         cp.PinnedCert,
		conn:               cp.Connection,
		bufferPool: sync.Pool{
			New: func() interface{} {
				// Larger buffer to reduce read syscalls and frame fragmentation for KVM streams
				return make([]byte, defaultBufferPoolSize)
			},
		},
	}
}

// Connect establishes a TCP connection to the endpoint specified in the Target struct.
// A concurrent CloseConnection cancels an in-flight dial or TLS handshake.
func (t *Target) Connect() error {
	for {
		t.connMu.Lock()
		// already connected and connection has been provided
		if t.conn != nil {
			t.connMu.Unlock()

			return nil
		}

		if t.connectDone == nil {
			break
		}

		done := t.connectDone
		t.connMu.Unlock()

		<-done
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.connectCancel = cancel
	t.connectDone = done
	t.connMu.Unlock()

	conn, err := t.dial(ctx)

	t.connMu.Lock()
	defer t.connMu.Unlock()

	canceled := ctx.Err() != nil

	cancel()

	t.connectCancel = nil
	t.connectDone = nil

	close(done)

	if err != nil {
		return err
	}

	if canceled {
		_ = conn.Close()

		return fmt.Errorf("connection to %s canceled: %w", t.endpoint, context.Canceled)
	}

	t.conn = conn

	return nil
}

// dial opens the TCP (and optionally TLS) connection; it must not hold connMu.
func (t *Target) dial(ctx context.Context) (net.Conn, error) {
	// Use a Dialer so we can enable TCP keep-alives and TCP_NODELAY for lower latency.
	d := &net.Dialer{KeepAlive: defaultKeepAlive}

	if t.UseTLS {
		// Build TLS config with optional pinning
		var config *tls.Config
		if len(t.PinnedCert) > 0 {
			config = &tls.Config{
				InsecureSkipVerify:    t.InsecureSkipVerify,
				VerifyPeerCertificate: pinnedCertVerifier(t.PinnedCert),
			}
		} else {
			config = &tls.Config{InsecureSkipVerify: t.InsecureSkipVerify}
		}

		// Establish plain TCP first to set socket options
		plainConn, err := d.DialContext(ctx, "tcp", t.endpoint)
		if err != nil {
			return nil, fmt.Errorf("failed to connect to %s: %w", t.endpoint, err)
		}

		if tcp, ok := plainConn.(*net.TCPConn); ok {
			// Best-effort; ignore error to avoid failing connection setup
			_ = tcp.SetNoDelay(true)
			_ = tcp.SetReadBuffer(tcpSocketBufferSize)
			_ = tcp.SetWriteBuffer(tcpSocketBufferSize)
		}

		tlsConn := tls.Client(plainConn, config)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = plainConn.Close()

			return nil, fmt.Errorf("TLS handshake failed with %s: %w", t.endpoint, err)
		}

		return tlsConn, nil
	}

	// Non-TLS path
	c, err := d.DialContext(ctx, "tcp", t.endpoint)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to %s: %w", t.endpoint, err)
	}

	if tcp, ok := c.(*net.TCPConn); ok {
		_ = tcp.SetNoDelay(true)
		_ = tcp.SetReadBuffer(tcpSocketBufferSize)
		_ = tcp.SetWriteBuffer(tcpSocketBufferSize)
	}

	return c, nil
}

// Send sends data to the connected TCP endpoint in the Target struct.
func (t *Target) Send(data []byte) error {
	t.connMu.RLock()
	conn := t.conn
	t.connMu.RUnlock()

	if conn == nil {
		return fmt.Errorf("no active connection")
	}

	_, err := conn.Write(data)
	if err != nil {
		return fmt.Errorf("failed to send data: %w", err)
	}

	return nil
}

// Receive reads data from the connected TCP endpoint in the Target struct.
func (t *Target) Receive() ([]byte, error) {
	t.connMu.RLock()
	conn := t.conn
	t.connMu.RUnlock()

	if conn == nil {
		return nil, fmt.Errorf("no active connection")
	}

	tmp := t.bufferPool.Get().([]byte)
	defer t.bufferPool.Put(tmp) //nolint:staticcheck // changing the argument to be pointer-like to avoid allocations caused issues.

	n, err := conn.Read(tmp)
	if err != nil {
		return nil, err
	}

	return append([]byte(nil), tmp[:n]...), nil
}

// CloseConnection cleanly closes the TCP connection.
func (t *Target) CloseConnection() error {
	t.connMu.Lock()
	conn := t.conn
	t.conn = nil
	cancelConnect := t.connectCancel

	if cancelConnect != nil {
		cancelConnect()
	}

	t.connMu.Unlock()

	if conn == nil {
		if cancelConnect != nil {
			return nil
		}

		return fmt.Errorf("no active connection to close")
	}

	err := conn.Close()
	if err != nil {
		return fmt.Errorf("failed to close connection: %w", err)
	}

	return nil
}
