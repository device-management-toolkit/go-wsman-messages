/*********************************************************************
 * Copyright (c) Intel Corporation 2026
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

package client

import (
	"crypto/tls"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/apf"
)

const (
	ciraRedirectionPort    = 16994
	ciraRedirectionTimeout = 60 * time.Second
	windowAdjustThreshold  = apf.LME_RX_WINDOW_SIZE / 2
)

var (
	errNoActiveRedirectionChannel = errors.New("no active CIRA redirection channel")
	errRedirectionConnectAborted  = fmt.Errorf("%w: closed during channel open", errNoActiveRedirectionChannel)
)

// CIRARedirectionTarget implements the WSMan interface for raw binary streaming
// over a long-lived APF channel through a CIRA tunnel.
// CloseConnection is safe to call concurrently with Connect, Send and Receive.
type CIRARedirectionTarget struct {
	manager CIRAChannelManager
	timeout time.Duration
	mu      sync.Mutex // guards conn, conn.bytesReceived and gen; never held across I/O
	writeMu sync.Mutex // orders writes against teardown; acquire before mu
	conn    *redirectionConn
	gen     uint64 // bumped by Connect and CloseConnection; an open whose gen is stale is abandoned
}

// redirectionConn gives each opened channel a comparable identity, since
// CIRAChannel implementations need not be comparable.
type redirectionConn struct {
	ch            CIRAChannel
	bytesReceived uint32
}

// NewCIRARedirectionTarget creates a new CIRA redirection target.
func NewCIRARedirectionTarget(manager CIRAChannelManager) *CIRARedirectionTarget {
	return &CIRARedirectionTarget{
		manager: manager,
		timeout: ciraRedirectionTimeout,
	}
}

// Connect opens an APF channel to port 16994 on the device through the CIRA tunnel.
// If a channel is already open it is reused; one closed by the manager is released and replaced.
// A newer Connect or CloseConnection supersedes an open still in progress, which then
// releases its channel once the handshake finishes.
func (c *CIRARedirectionTarget) Connect() error {
	c.mu.Lock()

	if c.conn != nil && !c.conn.ch.IsClosed() {
		c.mu.Unlock()

		return nil
	}

	stale := c.conn
	c.conn = nil
	c.gen++
	gen := c.gen
	c.mu.Unlock()

	if stale != nil {
		c.teardown(stale)
	}

	channel := c.manager.RegisterAPFChannel()

	logrus.Infof("CIRA Redirection: opening channel %d to port %d", channel.GetSenderChannel(), ciraRedirectionPort)

	// Send APF_CHANNEL_OPEN for redirection port
	openMsg := apf.ChannelOpenPort(int(channel.GetSenderChannel()), ciraRedirectionPort)

	if err := c.writeIfCurrent(gen, channel.GetSenderChannel(), openMsg.Bytes()); err != nil {
		c.manager.UnregisterAPFChannel(channel.GetSenderChannel())

		if errors.Is(err, errRedirectionConnectAborted) {
			return err
		}

		return fmt.Errorf("failed to send channel open: %w", err)
	}

	// Wait for channel open confirmation
	if err := channel.WaitForOpen(c.timeout); err != nil {
		c.manager.UnregisterAPFChannel(channel.GetSenderChannel())

		return fmt.Errorf("failed to open APF channel for redirection: %w", err)
	}

	c.mu.Lock()

	if c.gen != gen {
		c.mu.Unlock()
		c.release(channel)

		return errRedirectionConnectAborted
	}

	if channel.IsClosed() {
		c.mu.Unlock()
		c.manager.UnregisterAPFChannel(channel.GetSenderChannel())

		return fmt.Errorf("CIRA redirection channel closed during open: %w", errNoActiveRedirectionChannel)
	}

	c.conn = &redirectionConn{ch: channel}
	c.mu.Unlock()

	logrus.Infof("CIRA Redirection: channel %d opened, recipient=%d, txWindow=%d",
		channel.GetSenderChannel(), channel.GetRecipientChannel(), channel.GetTXWindow())

	return nil
}

// activeConn returns the current connection, or nil once closed.
func (c *CIRARedirectionTarget) activeConn() *redirectionConn {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.conn
}

// isActive reports whether conn is still the target's open connection.
func (c *CIRARedirectionTarget) isActive(conn *redirectionConn) bool {
	return c.activeConn() == conn
}

// writeActive writes msg only if conn is still open, so nothing follows CHANNEL_CLOSE.
func (c *CIRARedirectionTarget) writeActive(conn *redirectionConn, msg []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if !c.isActive(conn) {
		return errNoActiveRedirectionChannel
	}

	if writer, ok := c.manager.(CIRAChannelWriter); ok {
		active, err := writer.WriteToConnectionIfActive(conn.ch.GetSenderChannel(), msg)
		if !active {
			return errNoActiveRedirectionChannel
		}

		return err
	}

	if conn.ch.IsClosed() {
		return errNoActiveRedirectionChannel
	}

	return c.manager.WriteToConnection(msg)
}

// writeIfCurrent writes msg only if no later Connect or CloseConnection has bumped gen.
func (c *CIRARedirectionTarget) writeIfCurrent(gen uint64, senderChannel uint32, msg []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	c.mu.Lock()
	current := c.gen == gen
	c.mu.Unlock()

	if !current {
		return errRedirectionConnectAborted
	}

	if writer, ok := c.manager.(CIRAChannelWriter); ok {
		active, err := writer.WriteToConnectionIfActive(senderChannel, msg)
		if !active {
			return errRedirectionConnectAborted
		}

		return err
	}

	return c.manager.WriteToConnection(msg)
}

// Send sends raw bytes via APF_CHANNEL_DATA with TX window flow control.
func (c *CIRARedirectionTarget) Send(data []byte) error {
	conn := c.activeConn()
	if conn == nil {
		return errNoActiveRedirectionChannel
	}

	ch := conn.ch

	offset := 0

	for offset < len(data) {
		// Wait for transmit window if needed
		for ch.GetTXWindow() == 0 {
			bytesToAdd, err := ch.ReceiveWindowAdjust(c.timeout)
			if err != nil {
				if !c.isActive(conn) {
					return errNoActiveRedirectionChannel
				}

				return fmt.Errorf("timeout waiting for window adjust: %w", err)
			}

			ch.AddTXWindow(bytesToAdd)
		}

		// Calculate chunk size
		chunkSize := len(data) - offset
		if uint32(chunkSize) > ch.GetTXWindow() {
			chunkSize = int(ch.GetTXWindow())
		}

		if chunkSize > apf.LME_RX_WINDOW_SIZE {
			chunkSize = apf.LME_RX_WINDOW_SIZE
		}

		chunk := data[offset : offset+chunkSize]

		dataMsg := apf.BuildChannelDataBytes(ch.GetRecipientChannel(), chunk)

		if err := c.writeActive(conn, dataMsg); err != nil {
			if errors.Is(err, errNoActiveRedirectionChannel) {
				return err
			}

			return fmt.Errorf("failed to send redirection data: %w", err)
		}

		ch.SubtractTXWindow(uint32(chunkSize))
		offset += chunkSize
	}

	return nil
}

// Receive reads raw bytes from the APF channel as they arrive.
func (c *CIRARedirectionTarget) Receive() ([]byte, error) {
	conn := c.activeConn()
	if conn == nil {
		return nil, errNoActiveRedirectionChannel
	}

	ch := conn.ch

	data, err := ch.ReceiveData(c.timeout)
	if err != nil {
		if !c.isActive(conn) {
			return nil, errNoActiveRedirectionChannel
		}

		return nil, err
	}

	var adjust uint32

	c.mu.Lock()

	if c.conn != conn {
		c.mu.Unlock()

		return nil, errNoActiveRedirectionChannel
	}

	conn.bytesReceived += uint32(len(data))

	// Send WINDOW_ADJUST when threshold reached
	if conn.bytesReceived >= windowAdjustThreshold {
		adjust = conn.bytesReceived
		conn.bytesReceived = 0
	}

	c.mu.Unlock()

	if adjust > 0 {
		adjustMsg := apf.BuildChannelWindowAdjustBytes(ch.GetRecipientChannel(), adjust)

		if err := c.writeActive(conn, adjustMsg); err != nil && !errors.Is(err, errNoActiveRedirectionChannel) {
			logrus.Warnf("CIRA Redirection: failed to send window adjust: %v", err)
		}
	}

	return data, nil
}

// CloseConnection sends APF_CHANNEL_CLOSE and unregisters the channel.
// It is idempotent and leaves the shared CIRA tunnel connection open.
// A Connect still waiting for the open confirmation releases its channel and fails.
// Channels implementing CIRAChannelWaitCanceler have pending waits woken;
// otherwise waits last until timeout. Closing the channel is left to the manager.
// Transport writes are not cancelled and may delay teardown.
func (c *CIRARedirectionTarget) CloseConnection() error {
	c.mu.Lock()
	conn := c.conn
	c.conn = nil
	c.gen++
	c.mu.Unlock()

	if conn != nil {
		c.teardown(conn)
	}

	return nil
}

// teardown wakes waiters on a detached conn and releases its channel.
func (c *CIRARedirectionTarget) teardown(conn *redirectionConn) {
	ch := conn.ch

	// Wake blocked listeners before the potentially slow close write.
	if canceler, ok := ch.(CIRAChannelWaitCanceler); ok {
		canceler.CancelWaits()
	}

	c.release(ch)
}

// release sends APF_CHANNEL_CLOSE for a confirmed channel, then unregisters it.
func (c *CIRARedirectionTarget) release(ch CIRAChannel) {
	if ch.GetRecipientChannel() == 0 {
		c.manager.UnregisterAPFChannel(ch.GetSenderChannel())

		return
	}

	closeMsg := apf.BuildChannelCloseBytes(ch.GetRecipientChannel())

	c.writeMu.Lock()
	if writer, ok := c.manager.(CIRAChannelWriter); ok {
		_, err := writer.WriteToConnectionIfActive(ch.GetSenderChannel(), closeMsg)
		if err != nil {
			logrus.Warnf("CIRA Redirection: failed to send channel close: %v", err)
		}
	} else {
		err := c.manager.WriteToConnection(closeMsg)
		if err != nil {
			logrus.Warnf("CIRA Redirection: failed to send channel close: %v", err)
		}
	}
	c.writeMu.Unlock()

	c.manager.UnregisterAPFChannel(ch.GetSenderChannel())
}

// Post is not used for redirection.
func (c *CIRARedirectionTarget) Post(_ string) ([]byte, error) {
	return nil, errors.New("Post not supported for CIRA redirection")
}

// IsAuthenticated returns false — redirection handles auth at the protocol level.
func (c *CIRARedirectionTarget) IsAuthenticated() bool {
	return false
}

// GetServerCertificate is not supported for CIRA redirection.
func (c *CIRARedirectionTarget) GetServerCertificate() (*tls.Certificate, error) {
	return nil, errors.New("GetServerCertificate not supported for CIRA redirection")
}
