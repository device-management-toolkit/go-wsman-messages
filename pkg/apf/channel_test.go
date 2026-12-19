package apf

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func openTestChannel(t *testing.T, window uint32, write func([]byte) error) *Channel {
	t.Helper()

	channel := NewChannel(17, 16, write)

	frame := []byte{APF_CHANNEL_OPEN_CONFIRMATION}
	for _, value := range []uint32{17, 3, window, 0} {
		frame = binary.BigEndian.AppendUint32(frame, value)
	}

	_, err := channel.Handle(frame)
	require.NoError(t, err)
	require.NoError(t, channel.WaitOpen(context.Background()))

	return channel
}

func TestChannelSendWindowAndMessageLimit(t *testing.T) {
	var mu sync.Mutex

	var frames [][]byte

	wrote := make(chan struct{}, 10)
	channel := openTestChannel(t, 3, func(frame []byte) error {
		mu.Lock()
		frames = append(frames, append([]byte(nil), frame...))
		mu.Unlock()
		wrote <- struct{}{}

		return nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- channel.Send(ctx, []byte("abcdefgh"), 11) }()

	for range 2 {
		select {
		case <-wrote:
		case <-ctx.Done():
			t.Fatal("send did not consume initial peer window")
		}
	}

	select {
	case <-wrote:
		t.Fatal("send exceeded the peer window")
	default:
	}

	_, err := channel.Handle(BuildChannelWindowAdjustBytes(17, 5))
	require.NoError(t, err)
	require.NoError(t, <-done)

	mu.Lock()
	defer mu.Unlock()

	var payload []byte

	for _, frame := range frames {
		require.LessOrEqual(t, len(frame), 11)
		require.Equal(t, uint32(3), binary.BigEndian.Uint32(frame[1:5]))
		payload = append(payload, frame[9:]...)
	}

	require.Equal(t, "abcdefgh", string(payload))
}

func TestChannelDeliveryCreditAndEOF(t *testing.T) {
	var credits [][]byte

	channel := openTestChannel(t, 10, func(frame []byte) error {
		credits = append(credits, append([]byte(nil), frame...))

		return nil
	})
	_, err := channel.Handle(BuildChannelDataBytes(17, []byte("12345678")))
	require.NoError(t, err)
	require.Empty(t, credits)
	require.NoError(t, channel.Deliver(context.Background(), func(data []byte) error {
		require.Equal(t, "12345678", string(data))
		require.Empty(t, credits)

		return nil
	}))
	require.Len(t, credits, 1)

	_, err = channel.Handle(BuildChannelDataBytes(17, []byte("final")))
	require.NoError(t, err)
	reply, err := channel.Handle(BuildChannelCloseBytes(17))
	require.NoError(t, err)
	require.Equal(t, BuildChannelCloseBytes(3), reply)
	require.NoError(t, channel.Deliver(context.Background(), func(data []byte) error {
		require.Equal(t, "final", string(data))

		return nil
	}))
	require.ErrorIs(t, channel.Deliver(context.Background(), func([]byte) error { return nil }), io.EOF)
	require.True(t, channel.IsClosed())
}

func TestChannelStaleCloseAndCancellation(t *testing.T) {
	channel := openTestChannel(t, 0, func([]byte) error { return nil })
	reply, err := channel.Handle(BuildChannelCloseBytes(0))
	require.NoError(t, err)
	require.Empty(t, reply)
	require.False(t, channel.IsClosed())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, channel.Send(ctx, []byte("blocked"), 100), context.Canceled)
	require.Error(t, channel.Send(context.Background(), []byte("bad limit"), 9))
	require.NoError(t, channel.Close())
	require.False(t, channel.IsClosed())
	reply, err = channel.Handle(BuildChannelCloseBytes(17))
	require.NoError(t, err)
	require.Empty(t, reply)
	require.True(t, channel.IsClosed())
}

func TestChannelFailureAndReceiveLimit(t *testing.T) {
	channel := openTestChannel(t, 1, func([]byte) error { return nil })
	_, err := channel.Handle(BuildChannelDataBytes(17, make([]byte, 17)))
	require.ErrorIs(t, err, ErrReceiveWindowExceeded)
	channel.Fail(errors.New("disconnected"))
	require.ErrorContains(t, channel.Deliver(context.Background(), func([]byte) error { return nil }), "disconnected")
}

type disconnectTestHandler struct {
	DefaultHandler
	reason uint32
}

func (h *disconnectTestHandler) OnDisconnect(reason uint32) { h.reason = reason }

func TestChannelProcessorOptions(t *testing.T) {
	frame := ChannelOpenPortWithWindow(2, 16993, 32768)
	data := frame.Bytes()
	windowOffset := 5 + binary.BigEndian.Uint32(data[1:5]) + 4
	require.Equal(t, uint32(32768), binary.BigEndian.Uint32(data[windowOffset:windowOffset+4]))

	handler := &disconnectTestHandler{}
	processor := NewProcessorWithOptions(handler, ProcessorOptions{RejectIncomingChannels: true})
	reply := processor.Process(data, nil)
	require.Equal(t, byte(APF_CHANNEL_OPEN_FAILURE), reply.Bytes()[0])
	require.Equal(t, uint32(2), binary.BigEndian.Uint32(reply.Bytes()[1:5]))
	require.Equal(t, uint32(1), binary.BigEndian.Uint32(reply.Bytes()[5:9]))

	legacyReply := NewProcessor(nil).Process(data, nil)
	require.Zero(t, legacyReply.Len())
	processor.Process(binary.BigEndian.AppendUint32([]byte{APF_DISCONNECT}, 11), nil)
	require.Equal(t, uint32(11), handler.reason)

	emptyReply := processor.Process(nil, nil)
	require.Zero(t, emptyReply.Len())

	for length := range data {
		_, _ = ChannelOpenSender(data[:length])
	}
}

func TestChannelErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	channel := NewChannel(17, 0, nil)
	require.ErrorIs(t, channel.WaitOpen(ctx), context.Canceled)
	require.ErrorIs(t, channel.Deliver(ctx, func([]byte) error { return nil }), context.Canceled)
	require.NoError(t, channel.Close())
	_, err := channel.Handle(nil)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)

	for _, kind := range []byte{APF_CHANNEL_DATA, APF_CHANNEL_WINDOW_ADJUST, APF_CHANNEL_OPEN_FAILURE, APF_CHANNEL_OPEN_CONFIRMATION} {
		frame := binary.BigEndian.AppendUint32([]byte{kind}, 17)
		_, err := channel.Handle(frame)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	}

	failure := binary.BigEndian.AppendUint32([]byte{APF_CHANNEL_OPEN_FAILURE}, 17)
	failure = binary.BigEndian.AppendUint32(failure, 4)
	_, err = channel.Handle(failure)
	require.NoError(t, err)
	err = channel.WaitOpen(context.Background())
	require.ErrorIs(t, err, ErrChannelOpenFailure)

	var openError *ChannelOpenError

	require.ErrorAs(t, err, &openError)
	require.Equal(t, uint32(4), openError.Reason)
	require.Contains(t, openError.Error(), "reason 4")
	require.ErrorIs(t, channel.Send(context.Background(), []byte("x"), 100), err)
	channel = openTestChannel(t, ^uint32(0), func([]byte) error { return nil })
	_, err = channel.Handle(BuildChannelWindowAdjustBytes(17, 1))
	require.ErrorIs(t, err, ErrWindowOverflow)
	channel = openTestChannel(t, 10, func([]byte) error { return io.ErrShortWrite })
	require.ErrorIs(t, channel.Send(context.Background(), []byte("x"), 100), io.ErrShortWrite)
	require.True(t, channel.IsClosed())
	channel = openTestChannel(t, 10, nil)
	require.ErrorIs(t, channel.Send(context.Background(), []byte("x"), 100), ErrNoWriter)
	require.ErrorIs(t, channel.Send(context.Background(), []byte("x"), 9), ErrMessageLimit)
}

func TestChannelCreditBatchingAndDrain(t *testing.T) {
	var credits []uint32

	channel := openTestChannel(t, 10, func(frame []byte) error {
		require.Equal(t, byte(APF_CHANNEL_WINDOW_ADJUST), frame[0])
		credits = append(credits, binary.BigEndian.Uint32(frame[5:9]))

		return nil
	})
	deliver := func() {
		require.NoError(t, channel.Deliver(context.Background(), func([]byte) error { return nil }))
	}

	// Under a burst, small chunks below half the window are batched.
	for _, chunk := range []string{"ab", "cd", "ef"} {
		_, err := channel.Handle(BuildChannelDataBytes(17, []byte(chunk)))
		require.NoError(t, err)
	}

	deliver()
	deliver()
	require.Empty(t, credits)

	// Draining the queue flushes the pending credit even though it is below half the window.
	deliver()
	require.Equal(t, []uint32{6}, credits)

	// The window is fully restored, so the peer can send it all again.
	_, err := channel.Handle(BuildChannelDataBytes(17, make([]byte, 16)))
	require.NoError(t, err)
	_, err = channel.Handle(BuildChannelDataBytes(17, []byte("x")))
	require.ErrorIs(t, err, ErrReceiveWindowExceeded)
}

func TestChannelOutOfOrderDeliveryRestoresCredit(t *testing.T) {
	credits := make(chan uint32, 2)
	channel := NewChannel(17, 4096, func(frame []byte) error {
		credits <- binary.BigEndian.Uint32(frame[5:9])

		return nil
	})

	confirm := []byte{APF_CHANNEL_OPEN_CONFIRMATION}
	for _, value := range []uint32{17, 3, 4096, 0} {
		confirm = binary.BigEndian.AppendUint32(confirm, value)
	}

	_, err := channel.Handle(confirm)
	require.NoError(t, err)
	require.NoError(t, channel.WaitOpen(context.Background()))

	_, err = channel.Handle(BuildChannelDataBytes(17, []byte("a")))
	require.NoError(t, err)
	_, err = channel.Handle(BuildChannelDataBytes(17, []byte("bc")))
	require.NoError(t, err)

	firstCallback := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstDone := make(chan error, 1)

	go func() {
		firstDone <- channel.Deliver(context.Background(), func([]byte) error {
			close(firstCallback)
			<-releaseFirst

			return nil
		})
	}()

	<-firstCallback

	secondDone := make(chan error, 1)

	go func() {
		secondDone <- channel.Deliver(context.Background(), func([]byte) error { return nil })
	}()

	require.NoError(t, <-secondDone)
	require.Equal(t, uint32(2), <-credits)

	close(releaseFirst)
	require.NoError(t, <-firstDone)
	require.Equal(t, uint32(1), <-credits)
}

func TestChannelCloseBeforeConfirmation(t *testing.T) {
	channel := NewChannel(17, 0, func([]byte) error {
		t.Fatal("no frame may be written before confirmation")

		return nil
	})
	require.NoError(t, channel.Close())
	require.ErrorIs(t, channel.WaitOpen(context.Background()), io.EOF)
	require.False(t, channel.IsClosed())

	confirmation := []byte{APF_CHANNEL_OPEN_CONFIRMATION}
	for _, value := range []uint32{17, 3, 100, 0} {
		confirmation = binary.BigEndian.AppendUint32(confirmation, value)
	}

	reply, err := channel.Handle(confirmation)
	require.NoError(t, err)
	require.Equal(t, BuildChannelCloseBytes(3), reply)
	require.ErrorIs(t, channel.Send(context.Background(), []byte("x"), 100), io.ErrClosedPipe)

	reply, err = channel.Handle(BuildChannelCloseBytes(17))
	require.NoError(t, err)
	require.Empty(t, reply)
	require.True(t, channel.IsClosed())
}

func TestChannelDrainFlushesWithheldCredit(t *testing.T) {
	var credits [][]byte

	channel := NewChannel(17, 4096, func(frame []byte) error {
		credits = append(credits, append([]byte(nil), frame...))

		return nil
	})

	confirm := []byte{APF_CHANNEL_OPEN_CONFIRMATION}
	for _, value := range []uint32{17, 3, 100, 0} {
		confirm = binary.BigEndian.AppendUint32(confirm, value)
	}

	_, err := channel.Handle(confirm)
	require.NoError(t, err)

	_, err = channel.Handle(BuildChannelDataBytes(17, make([]byte, 1024)))
	require.NoError(t, err)
	require.NoError(t, channel.Deliver(context.Background(), func([]byte) error { return nil }))
	require.Equal(t, [][]byte{BuildChannelWindowAdjustBytes(3, 1024)}, credits)
}

func TestChannelSendCancelBehindBlockedSender(t *testing.T) {
	channel := openTestChannel(t, 1, func([]byte) error { return nil })

	first := make(chan error, 1)
	go func() { first <- channel.Send(context.Background(), []byte("ab"), 100) }()

	// Wait until the first sender has consumed the window and holds the send slot.
	require.Eventually(t, func() bool {
		channel.mu.Lock()
		defer channel.mu.Unlock()

		return channel.txWindow == 0
	}, time.Second, time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	require.ErrorIs(t, channel.Send(ctx, []byte("c"), 100), context.DeadlineExceeded)

	_, err := channel.Handle(BuildChannelWindowAdjustBytes(17, 1))
	require.NoError(t, err)
	require.NoError(t, <-first)
}

func TestChannelCloseAbandonedOpen(t *testing.T) {
	channel := NewChannel(17, 16, func([]byte) error { return nil })

	waited := make(chan error, 1)
	go func() { waited <- channel.WaitOpen(context.Background()) }()

	require.NoError(t, channel.Close())
	require.ErrorIs(t, <-waited, io.EOF)

	confirm := []byte{APF_CHANNEL_OPEN_CONFIRMATION}
	for _, value := range []uint32{17, 3, 100, 0} {
		confirm = binary.BigEndian.AppendUint32(confirm, value)
	}

	reply, err := channel.Handle(confirm)
	require.NoError(t, err)
	require.Equal(t, BuildChannelCloseBytes(3), reply)
	require.ErrorIs(t, channel.WaitOpen(context.Background()), io.EOF)

	reply, err = channel.Handle(BuildChannelCloseBytes(17))
	require.NoError(t, err)
	require.Empty(t, reply)
	require.True(t, channel.IsClosed())
}
