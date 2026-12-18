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
	maxChannelWindow  = uint64(1<<32 - 1)
)

var (
	ErrWindowOverflow        = errors.New("APF transmit window overflow")
	ErrReceiveWindowExceeded = errors.New("APF data exceeds advertised receive window")
	ErrNoWriter              = errors.New("APF channel has no writer")
	ErrMessageLimit          = errors.New("MEI message limit must exceed APF data header size")
)

// frameWord reads the big-endian word at offset; APF channel frames are one type byte followed by words.
func frameWord(frame []byte, offset uint64) (uint32, error) {
	if offset+4 > uint64(len(frame)) {
		return 0, io.ErrUnexpectedEOF
	}

	return binary.BigEndian.Uint32(frame[offset : offset+4]), nil
}

// ChannelNumber returns the channel number that follows the message type of a channel frame.
func ChannelNumber(frame []byte) (uint32, error) {
	return frameWord(frame, 1)
}

type ChannelOpenError struct {
	Reason uint32
}

func (e *ChannelOpenError) Error() string {
	return fmt.Sprintf("%s: reason %d", ErrChannelOpenFailure, e.Reason)
}

func (e *ChannelOpenError) Unwrap() error { return ErrChannelOpenFailure }

// Channel is the flow-controlled per-channel state for opt-in callers (LME).
// Session and the ProcessChannel* helpers stay for CIRA and legacy callers; put new fixes here.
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
	abandoned     bool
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

// closedLocked reports whether either side closed, the channel was abandoned, or it failed; c.mu must be held.
func (c *Channel) closedLocked() bool {
	return c.err != nil || c.abandoned || c.closeSent || c.closeReceived
}

func (c *Channel) WaitOpen(ctx context.Context) error {
	for {
		c.mu.Lock()
		opened, err, changed := c.opened, c.err, c.changed
		closed := c.closedLocked()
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
	number, err := ChannelNumber(frame)
	if err != nil {
		return nil, err
	}

	if number != c.local {
		return nil, nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	switch frame[0] {
	case APF_CHANNEL_OPEN_CONFIRMATION:
		peer, err := frameWord(frame, 5)
		if err != nil {
			return nil, err
		}

		window, err := frameWord(frame, 9)
		if err != nil {
			return nil, err
		}

		if !c.opened && c.err == nil {
			c.peer = peer
			c.txWindow = uint64(window)
			c.opened = true

			// AMT allocated a slot for a channel we already gave up on; release it.
			if c.abandoned {
				c.closeSent = true
				c.signalLocked()

				return BuildChannelCloseBytes(peer), nil
			}
		}
	case APF_CHANNEL_OPEN_FAILURE:
		reason, err := frameWord(frame, 5)
		if err != nil {
			return nil, err
		}

		c.err = &ChannelOpenError{Reason: reason}
	case APF_CHANNEL_WINDOW_ADJUST:
		increment, err := frameWord(frame, 5)
		if err != nil {
			return nil, err
		}

		if c.txWindow+uint64(increment) > maxChannelWindow {
			return nil, ErrWindowOverflow
		}

		c.txWindow += uint64(increment)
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
	length, err := frameWord(frame, 5)
	if err != nil {
		return err
	}

	if uint64(length) != uint64(len(frame)-channelHeaderSize) {
		return io.ErrUnexpectedEOF
	}

	if c.closedLocked() {
		return nil
	}

	if !c.opened || uint64(length) > c.rxAvailable {
		return ErrReceiveWindowExceeded
	}

	if length != 0 {
		c.queue = append(c.queue, append([]byte(nil), frame[channelHeaderSize:]...))
		c.rxAvailable -= uint64(length)
	}

	return nil
}

func (c *Channel) writeFrame(frame []byte) error {
	c.wireMu.Lock()
	defer c.wireMu.Unlock()

	c.mu.Lock()
	closed := c.closedLocked()
	c.mu.Unlock()

	if closed && frame[0] != APF_CHANNEL_CLOSE {
		return io.ErrClosedPipe
	}

	if c.write == nil {
		return ErrNoWriter
	}

	if err := c.write(frame); err != nil {
		c.Fail(err)

		return err
	}

	return nil
}

func (c *Channel) Send(ctx context.Context, data []byte, maxMessageLength uint32) error {
	if maxMessageLength <= channelHeaderSize {
		return ErrMessageLimit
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
		if c.closedLocked() || !c.opened {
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
			drained := len(c.queue) == 0
			c.mu.Unlock()

			if err := deliver(data); err != nil {
				return err
			}

			return c.credit(uint32(len(data)), drained)
		}

		err, closed, changed := c.err, c.closedLocked(), c.changed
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

// credit batches WINDOW_ADJUST under bursts, but flushes once the queue is drained so a
// peer that will not split a send to fit the remaining window is never left waiting.
func (c *Channel) credit(count uint32, drained bool) error {
	c.mu.Lock()
	if c.closedLocked() {
		c.mu.Unlock()

		return nil
	}

	c.consumed += count

	if !drained {
		drained = len(c.queue) == 0
	}

	if !drained && c.consumed < max(uint32(1), c.rxWindow/2) {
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
	if c.closeSent || c.abandoned {
		c.mu.Unlock()

		return nil
	}

	if !c.opened {
		// Nothing to send yet; a late OPEN_CONFIRMATION is answered with CLOSE in Handle.
		c.abandoned = true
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
	if len(frame) == 0 || frame[0] != APF_CHANNEL_OPEN {
		return 0, io.ErrUnexpectedEOF
	}

	length, err := frameWord(frame, 1)
	if err != nil {
		return 0, err
	}

	return frameWord(frame, 5+uint64(length))
}
