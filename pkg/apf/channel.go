package apf

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
)

const (
	channelHeaderSize = 9
	channelWordEnd    = 5
	channelWindowEnd  = 13
	maxChannelWindow  = uint64(1<<32 - 1)
)

type ChannelOpenError struct {
	Reason uint32
}

func (e *ChannelOpenError) Error() string {
	return fmt.Sprintf("%s: reason %d", ErrChannelOpenFailure, e.Reason)
}

func (e *ChannelOpenError) Unwrap() error { return ErrChannelOpenFailure }

type Channel struct {
	mu            sync.Mutex
	sendSlot      chan struct{}
	wireMu        sync.Mutex
	local         uint32
	peer          uint32
	txWindow      uint64
	rxAvailable   uint64
	rxWindow      uint32
	consumed      uint32
	opened        bool
	closeSent     bool
	closeReceived bool
	err           error
	queue         [][]byte
	changed       chan struct{}
	write         func([]byte) error
}

func NewChannel(local, receiveWindow uint32, write func([]byte) error) *Channel {
	if receiveWindow == 0 {
		receiveWindow = LME_RX_WINDOW_SIZE
	}

	return &Channel{
		local: local, rxWindow: receiveWindow, rxAvailable: uint64(receiveWindow),
		changed: make(chan struct{}), write: write,
		sendSlot: make(chan struct{}, 1),
	}
}

func (c *Channel) signalLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *Channel) Fail(err error) {
	if err == nil {
		err = io.ErrUnexpectedEOF
	}

	c.mu.Lock()
	if c.err == nil {
		c.err = err
	}

	c.signalLocked()
	c.mu.Unlock()
}

func (c *Channel) IsClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.err != nil || (c.closeSent && c.closeReceived)
}

func (c *Channel) WaitOpen(ctx context.Context) error {
	for {
		c.mu.Lock()
		opened, err, changed := c.opened, c.err, c.changed
		closed := c.closeSent || c.closeReceived
		c.mu.Unlock()

		if err != nil {
			return err
		}

		if closed {
			return io.EOF
		}

		if opened {
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func (c *Channel) Handle(frame []byte) ([]byte, error) {
	if len(frame) < channelWordEnd {
		return nil, io.ErrUnexpectedEOF
	}

	if binary.BigEndian.Uint32(frame[1:channelWordEnd]) != c.local {
		return nil, nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	switch frame[0] {
	case APF_CHANNEL_OPEN_CONFIRMATION:
		if len(frame) < channelWindowEnd {
			return nil, io.ErrUnexpectedEOF
		}

		if !c.opened && c.err == nil {
			c.peer = binary.BigEndian.Uint32(frame[channelWordEnd:channelHeaderSize])
			c.txWindow = uint64(binary.BigEndian.Uint32(frame[channelHeaderSize:channelWindowEnd]))
			c.opened = true

			if c.closeSent {
				// The open was abandoned locally; release the firmware channel slot.
				c.signalLocked()

				return BuildChannelCloseBytes(c.peer), nil
			}
		}
	case APF_CHANNEL_OPEN_FAILURE:
		if len(frame) < channelHeaderSize {
			return nil, io.ErrUnexpectedEOF
		}

		c.err = &ChannelOpenError{Reason: binary.BigEndian.Uint32(frame[channelWordEnd:channelHeaderSize])}
	case APF_CHANNEL_WINDOW_ADJUST:
		if len(frame) < channelHeaderSize {
			return nil, io.ErrUnexpectedEOF
		}

		increment := uint64(binary.BigEndian.Uint32(frame[channelWordEnd:channelHeaderSize]))
		if c.txWindow+increment > maxChannelWindow {
			return nil, errors.New("APF transmit window overflow")
		}

		c.txWindow += increment
	case APF_CHANNEL_DATA:
		if err := c.queueDataLocked(frame); err != nil {
			return nil, err
		}
	case APF_CHANNEL_CLOSE:
		if !c.opened {
			return nil, nil
		}

		c.closeReceived = true
		if !c.closeSent {
			c.closeSent = true
			c.signalLocked()

			return BuildChannelCloseBytes(c.peer), nil
		}
	}

	c.signalLocked()

	return nil, nil
}

func (c *Channel) queueDataLocked(frame []byte) error {
	if len(frame) < channelHeaderSize {
		return io.ErrUnexpectedEOF
	}

	length := uint64(binary.BigEndian.Uint32(frame[channelWordEnd:channelHeaderSize]))
	if length != uint64(len(frame)-channelHeaderSize) {
		return io.ErrUnexpectedEOF
	}

	if c.closeSent || c.closeReceived || c.err != nil {
		return nil
	}

	if !c.opened || length > c.rxAvailable {
		return errors.New("APF data exceeds advertised receive window")
	}

	if length != 0 {
		c.queue = append(c.queue, append([]byte(nil), frame[channelHeaderSize:]...))
		c.rxAvailable -= length
	}

	return nil
}

func (c *Channel) writeFrame(frame []byte) error {
	c.wireMu.Lock()
	defer c.wireMu.Unlock()

	c.mu.Lock()
	closed := c.closeSent || c.closeReceived || c.err != nil
	c.mu.Unlock()

	if closed && frame[0] != APF_CHANNEL_CLOSE {
		return io.ErrClosedPipe
	}

	if c.write == nil {
		return errors.New("APF channel has no writer")
	}

	if err := c.write(frame); err != nil {
		c.Fail(err)

		return err
	}

	return nil
}

func (c *Channel) Send(ctx context.Context, data []byte, maxMessageLength uint32) error {
	if maxMessageLength <= channelHeaderSize {
		return errors.New("MEI message limit must exceed APF data header size")
	}

	select {
	case c.sendSlot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}

	defer func() { <-c.sendSlot }()

	for len(data) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}

		c.mu.Lock()
		if c.err != nil || c.closeSent || c.closeReceived || !c.opened {
			err := c.err
			c.mu.Unlock()

			if err != nil {
				return err
			}

			return io.ErrClosedPipe
		}

		count := min(uint64(len(data)), c.txWindow, uint64(maxMessageLength-channelHeaderSize))
		peer, changed := c.peer, c.changed
		c.txWindow -= count
		c.mu.Unlock()

		if count == 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-changed:
			}

			continue
		}

		if err := c.writeFrame(BuildChannelDataBytes(peer, data[:int(count)])); err != nil {
			return err
		}

		data = data[int(count):]
	}

	return nil
}

func (c *Channel) Deliver(ctx context.Context, deliver func([]byte) error) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		c.mu.Lock()
		if len(c.queue) > 0 {
			data := c.queue[0]
			c.queue[0] = nil
			c.queue = c.queue[1:]
			c.mu.Unlock()

			if err := deliver(data); err != nil {
				return err
			}

			return c.credit(uint32(len(data)))
		}

		err, closed, changed := c.err, c.closeReceived || c.closeSent, c.changed
		c.mu.Unlock()

		if err != nil {
			return err
		}

		if closed {
			return io.EOF
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func (c *Channel) credit(count uint32) error {
	c.mu.Lock()
	if c.closeSent || c.closeReceived || c.err != nil {
		c.mu.Unlock()

		return nil
	}

	c.consumed += count
	// Batch below the threshold only while queued data remains; once drained,
	// flush so a peer waiting on credit is not stalled while Deliver waits.
	if len(c.queue) > 0 && c.consumed < max(uint32(1), c.rxWindow/2) {
		c.mu.Unlock()

		return nil
	}

	credit, peer := c.consumed, c.peer
	c.consumed = 0
	c.rxAvailable += uint64(credit)
	c.mu.Unlock()

	return c.writeFrame(BuildChannelWindowAdjustBytes(peer, credit))
}

func (c *Channel) Close() error {
	c.mu.Lock()
	if c.closeSent {
		c.mu.Unlock()

		return nil
	}

	if !c.opened {
		// Abandon an outstanding open: a late OPEN_CONFIRMATION is answered with CLOSE.
		c.closeSent = true
		c.queue = nil
		c.signalLocked()
		c.mu.Unlock()

		return nil
	}

	c.closeSent = true
	c.queue = nil
	peer := c.peer
	c.signalLocked()
	c.mu.Unlock()

	return c.writeFrame(BuildChannelCloseBytes(peer))
}

func ChannelOpenSender(frame []byte) (uint32, error) {
	if len(frame) < channelWordEnd || frame[0] != APF_CHANNEL_OPEN {
		return 0, io.ErrUnexpectedEOF
	}

	length := uint64(binary.BigEndian.Uint32(frame[1:channelWordEnd]))

	offset := uint64(channelWordEnd) + length
	if offset+4 > uint64(len(frame)) {
		return 0, io.ErrUnexpectedEOF
	}

	return binary.BigEndian.Uint32(frame[offset : offset+4]), nil
}
