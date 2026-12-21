/*********************************************************************
 * Copyright (c) Intel Corporation 2024
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

package client

import (
	"errors"
	"net"
	"sync"
	"time"
)

var errAPFChannelWaitCancelled = errors.New("channel wait cancelled")

// APFChannel represents an active APF channel for CIRA connections.
// It implements the CIRAChannel interface.
type APFChannel struct {
	SenderChannel        uint32
	RecipientChannel     uint32
	TXWindow             uint32
	DataChan             chan []byte // Incoming data from device
	OpenChan             chan error  // Signals channel open result
	WindowChan           chan uint32 // Window adjust notifications
	Closed               bool
	done                 chan struct{}
	cancel               chan struct{}
	cancelled            bool
	mu                   sync.Mutex
	lifecycleMu          sync.Mutex
	connectionGeneration uint64
}

// NewAPFChannel creates a new APF channel with the given sender channel ID.
func NewAPFChannel(senderChannel uint32) *APFChannel {
	return &APFChannel{
		SenderChannel: senderChannel,
		DataChan:      make(chan []byte, 100),
		OpenChan:      make(chan error, 1),
		WindowChan:    make(chan uint32, 10),
		done:          make(chan struct{}),
	}
}

// GetSenderChannel returns our channel ID.
func (c *APFChannel) GetSenderChannel() uint32 {
	return c.SenderChannel
}

// GetRecipientChannel returns the device's channel ID.
func (c *APFChannel) GetRecipientChannel() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.RecipientChannel
}

// SetRecipientChannel sets the device's channel ID.
func (c *APFChannel) SetRecipientChannel(channel uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.RecipientChannel = channel
}

// GetTXWindow returns the current transmit window.
func (c *APFChannel) GetTXWindow() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.TXWindow
}

// SetTXWindow sets the transmit window.
func (c *APFChannel) SetTXWindow(window uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.TXWindow = window
}

// AddTXWindow adds to the transmit window.
func (c *APFChannel) AddTXWindow(bytes uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.TXWindow += bytes
}

// SubtractTXWindow subtracts from the transmit window.
func (c *APFChannel) SubtractTXWindow(bytes uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if bytes > c.TXWindow {
		c.TXWindow = 0
	} else {
		c.TXWindow -= bytes
	}
}

// WaitForOpen waits for the channel open result with timeout.
func (c *APFChannel) WaitForOpen(timeout time.Duration) error {
	select {
	case err := <-c.OpenChan:
		return err
	case <-time.After(timeout):
		return errors.New("timeout waiting for channel open")
	}
}

// ReceiveData receives data from the channel with timeout.
func (c *APFChannel) ReceiveData(timeout time.Duration) ([]byte, error) {
	c.mu.Lock()

	if c.DataChan == nil {
		if c.Closed {
			c.mu.Unlock()

			return nil, errors.New("channel closed")
		}

		c.DataChan = make(chan []byte, 100)
	}

	dataChan := c.DataChan
	cancel := c.cancelChanLocked()
	c.mu.Unlock()

	select {
	case data, ok := <-dataChan:
		if !ok {
			return nil, errors.New("channel closed")
		}

		return data, nil
	case <-cancel:
		return nil, errAPFChannelWaitCancelled
	case <-time.After(timeout):
		return nil, errors.New("timeout waiting for data")
	}
}

// ReceiveWindowAdjust receives a window adjust notification with timeout.
func (c *APFChannel) ReceiveWindowAdjust(timeout time.Duration) (uint32, error) {
	c.mu.Lock()

	if c.Closed {
		c.mu.Unlock()

		return 0, errors.New("channel closed")
	}

	done := c.doneChanLocked()
	cancel := c.cancelChanLocked()
	c.mu.Unlock()

	select {
	case bytes := <-c.WindowChan:
		c.mu.Lock()
		defer c.mu.Unlock()

		if c.Closed {
			return 0, errors.New("channel closed")
		}

		return bytes, nil
	case <-done:
		return 0, errors.New("channel closed")
	case <-cancel:
		return 0, errAPFChannelWaitCancelled
	case <-time.After(timeout):
		return 0, errors.New("timeout waiting for window adjust")
	}
}

func (c *APFChannel) cancelChanLocked() <-chan struct{} {
	if c.cancel == nil {
		c.cancel = make(chan struct{})
	}

	return c.cancel
}

// doneChanLocked initializes closure notification while c.mu is held.
func (c *APFChannel) doneChanLocked() chan struct{} {
	if c.done == nil {
		c.done = make(chan struct{})
	}

	return c.done
}

// CancelWaits wakes pending ReceiveData and ReceiveWindowAdjust calls without
// closing the channel; it is idempotent and implements CIRAChannelWaitCanceler.
func (c *APFChannel) CancelWaits() {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.cancelled {
		return
	}

	if c.cancel == nil {
		c.cancel = make(chan struct{})
	}

	c.cancelled = true
	close(c.cancel)
}

// IsClosed returns true if the channel is closed.
func (c *APFChannel) IsClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.Closed
}

// SignalOpen signals that the channel has been opened (or failed to open).
func (c *APFChannel) SignalOpen(err error) {
	select {
	case c.OpenChan <- err:
	default:
	}
}

// SendData sends data to the channel's data buffer.
func (c *APFChannel) SendData(data []byte) {
	// Hold the lock across the non-blocking send so Close cannot close DataChan mid-send.
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.Closed {
		return
	}

	select {
	case c.DataChan <- data:
	default:
	}
}

// SendWindowAdjust sends a window adjust notification.
func (c *APFChannel) SendWindowAdjust(bytes uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.Closed {
		return
	}

	if c.WindowChan == nil {
		c.WindowChan = make(chan uint32, 10)
	}

	select {
	case c.WindowChan <- bytes:
	default:
	}
}

// Close marks the channel as closed and closes the data channel.
func (c *APFChannel) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.Closed {
		return
	}

	c.Closed = true

	if c.DataChan == nil {
		c.DataChan = make(chan []byte)
	}

	close(c.DataChan)
	close(c.doneChanLocked())
}

// APFChannelStore manages APF channels for a CIRA connection.
// It implements the CIRAChannelManager interface.
type APFChannelStore struct {
	channels             map[uint32]*APFChannel
	mu                   sync.Mutex
	writeMu              sync.Mutex
	nextChannelID        uint32
	connectionGeneration uint64
	conn                 net.Conn
}

// NewAPFChannelStore creates a new APF channel store.
func NewAPFChannelStore(conn net.Conn) *APFChannelStore {
	return &APFChannelStore{
		channels: make(map[uint32]*APFChannel),
		conn:     conn,
	}
}

// RegisterAPFChannel creates and registers a new APF channel.
// Implements CIRAChannelManager interface.
func (s *APFChannelStore) RegisterAPFChannel() CIRAChannel {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.nextChannelID++
	channelID := s.nextChannelID

	channel := NewAPFChannel(channelID)
	channel.connectionGeneration = s.connectionGeneration
	s.channels[channelID] = channel

	return channel
}

// UnregisterAPFChannel removes an APF channel.
// Implements CIRAChannelManager interface.
func (s *APFChannelStore) UnregisterAPFChannel(senderChannel uint32) {
	s.mu.Lock()
	ch, registered := s.channels[senderChannel]

	if registered {
		delete(s.channels, senderChannel)
	}
	s.mu.Unlock()

	if registered {
		ch.lifecycleMu.Lock()
		ch.Close()
		ch.lifecycleMu.Unlock()
	}
}

// GetConnection returns the underlying network connection.
// Implements CIRAChannelManager interface.
func (s *APFChannelStore) GetConnection() net.Conn {
	return s.conn
}

// GetChannel retrieves an APF channel by sender channel ID.
func (s *APFChannelStore) GetChannel(senderChannel uint32) *APFChannel {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.channels[senderChannel]
}

// SetConnection updates the underlying network connection.
func (s *APFChannelStore) SetConnection(conn net.Conn) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	channels := s.channels
	s.channels = make(map[uint32]*APFChannel)
	s.connectionGeneration++
	s.conn = conn
	s.mu.Unlock()

	for _, ch := range channels {
		ch.Close()
	}
}

// WriteToConnection writes data to the underlying connection with serialized access.
// This prevents interleaved APF messages when multiple channels write concurrently.
func (s *APFChannelStore) WriteToConnection(data []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	return s.writeLocked(data)
}

// WriteToConnectionIfActive validates channel registration under s.mu, then
// serializes lifecycle and network write ordering with UnregisterAPFChannel.
// s.mu is released before network I/O.
func (s *APFChannelStore) WriteToConnectionIfActive(senderChannel uint32, data []byte) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	channel, registered := s.channels[senderChannel]
	generation := s.connectionGeneration
	s.mu.Unlock()

	if !registered {
		return false, nil
	}

	channel.lifecycleMu.Lock()
	defer channel.lifecycleMu.Unlock()

	s.mu.Lock()
	channel, stillRegistered := s.channels[senderChannel]
	currentGeneration := s.connectionGeneration
	s.mu.Unlock()

	if !stillRegistered || currentGeneration != generation || channel.connectionGeneration != generation || channel.IsClosed() {
		return false, nil
	}

	return true, s.writeLocked(data)
}

func (s *APFChannelStore) writeLocked(data []byte) error {
	if err := s.conn.SetWriteDeadline(time.Now().Add(ciraTimeout)); err != nil {
		return err
	}

	_, err := s.conn.Write(data)

	return err
}

// CloseAll closes all channels in the store.
func (s *APFChannelStore) CloseAll() {
	s.mu.Lock()
	channels := s.channels
	s.channels = make(map[uint32]*APFChannel)
	s.mu.Unlock()

	for _, ch := range channels {
		ch.lifecycleMu.Lock()
		ch.Close()
		ch.lifecycleMu.Unlock()
	}
}
