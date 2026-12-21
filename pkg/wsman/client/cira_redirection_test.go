/*********************************************************************
 * Copyright (c) Intel Corporation 2026
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

package client

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/apf"
)

const (
	testSenderChannel    = 1
	testRecipientChannel = 42
	testWait             = 5 * time.Second
)

var errTestWrite = errors.New("write failed")

// signalingChannel reports when a blocking wait has been entered.
type signalingChannel struct {
	*APFChannel
	receiveEntered chan struct{}
	windowEntered  chan struct{}
	cancelled      chan struct{}
}

func newSignalingChannel() *signalingChannel {
	ch := NewAPFChannel(testSenderChannel)
	ch.SetRecipientChannel(testRecipientChannel)

	return &signalingChannel{
		APFChannel:     ch,
		receiveEntered: make(chan struct{}, 1),
		windowEntered:  make(chan struct{}, 1),
		cancelled:      make(chan struct{}, 1),
	}
}

func (s *signalingChannel) CancelWaits() {
	s.APFChannel.CancelWaits()

	select {
	case s.cancelled <- struct{}{}:
	default:
	}
}

func (s *signalingChannel) ReceiveData(timeout time.Duration) ([]byte, error) {
	s.receiveEntered <- struct{}{}

	return s.APFChannel.ReceiveData(timeout)
}

func (s *signalingChannel) ReceiveWindowAdjust(timeout time.Duration) (uint32, error) {
	s.windowEntered <- struct{}{}

	return s.APFChannel.ReceiveWindowAdjust(timeout)
}

type fakeManager struct {
	mu           sync.Mutex
	channel      CIRAChannel
	writes       [][]byte
	unregistered []uint32
	writeErr     error
	block        *writeBlock
	registered   int
}

// writeBlock parks the next WriteToConnection before it is recorded.
type writeBlock struct {
	entered chan struct{}
	release chan struct{}
}

func (m *fakeManager) blockNextWrite() *writeBlock {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.block = &writeBlock{entered: make(chan struct{}, 1), release: make(chan struct{})}

	return m.block
}

func (m *fakeManager) RegisterAPFChannel() CIRAChannel {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.registered++

	return m.channel
}

func (m *fakeManager) UnregisterAPFChannel(senderChannel uint32) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.unregistered = append(m.unregistered, senderChannel)
}

func (m *fakeManager) GetConnection() net.Conn { return nil }

func (m *fakeManager) WriteToConnection(data []byte) error {
	m.mu.Lock()
	b := m.block
	m.block = nil
	m.mu.Unlock()

	if b != nil {
		b.entered <- struct{}{}
		<-b.release
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.writes = append(m.writes, data)

	return m.writeErr
}

func (m *fakeManager) snapshot() (writes [][]byte, unregistered []uint32) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return append([][]byte(nil), m.writes...), append([]uint32(nil), m.unregistered...)
}

func newConnectedTarget(t *testing.T) (*CIRARedirectionTarget, *signalingChannel, *fakeManager) {
	t.Helper()

	ch := newSignalingChannel()
	ch.SignalOpen(nil)

	mgr := &fakeManager{channel: ch}
	target := NewCIRARedirectionTarget(mgr)

	require.NoError(t, target.Connect())

	return target, ch, mgr
}

func waitFor(t *testing.T, c <-chan struct{}) {
	t.Helper()

	select {
	case <-c:
	case <-time.After(testWait):
		t.Fatal("timed out waiting for signal")
	}
}

func assertClosedOnce(t *testing.T, mgr *fakeManager) {
	t.Helper()

	writes, unregistered := mgr.snapshot()

	closeMsg := apf.BuildChannelCloseBytes(testRecipientChannel)
	closes := 0

	for _, w := range writes {
		if string(w) == string(closeMsg) {
			closes++
		}
	}

	assert.Equal(t, 1, closes)
	assert.Equal(t, []uint32{testSenderChannel}, unregistered)
}

func TestCIRARedirectionCloseDuringBlockedReceive(t *testing.T) {
	target, ch, mgr := newConnectedTarget(t)

	errCh := make(chan error, 1)

	go func() {
		_, err := target.Receive()
		errCh <- err
	}()

	waitFor(t, ch.receiveEntered)
	require.NoError(t, target.CloseConnection())

	select {
	case err := <-errCh:
		assert.ErrorIs(t, err, errNoActiveRedirectionChannel)
	case <-time.After(testWait):
		t.Fatal("Receive did not unblock after CloseConnection")
	}

	assert.False(t, ch.IsClosed(), "closing the channel belongs to the manager")
	assertClosedOnce(t, mgr)
}

func TestCIRARedirectionCloseDuringBlockedSend(t *testing.T) {
	target, ch, mgr := newConnectedTarget(t)

	errCh := make(chan error, 1)

	go func() {
		errCh <- target.Send([]byte("data"))
	}()

	waitFor(t, ch.windowEntered)
	require.NoError(t, target.CloseConnection())

	select {
	case err := <-errCh:
		assert.ErrorIs(t, err, errNoActiveRedirectionChannel)
	case <-time.After(testWait):
		t.Fatal("Send did not unblock after CloseConnection")
	}

	assertClosedOnce(t, mgr)
}

func TestCIRARedirectionRepeatedAndConcurrentClose(t *testing.T) {
	target, _, mgr := newConnectedTarget(t)

	var wg sync.WaitGroup

	for range 8 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			assert.NoError(t, target.CloseConnection())
		}()
	}

	wg.Wait()

	require.NoError(t, target.CloseConnection())
	assertClosedOnce(t, mgr)
}

func TestCIRARedirectionOperationsAfterClose(t *testing.T) {
	target, _, _ := newConnectedTarget(t)

	require.NoError(t, target.CloseConnection())

	assert.ErrorIs(t, target.Send([]byte("x")), errNoActiveRedirectionChannel)

	_, err := target.Receive()
	assert.ErrorIs(t, err, errNoActiveRedirectionChannel)
}

func TestCIRARedirectionNeverConnected(t *testing.T) {
	target := NewCIRARedirectionTarget(&fakeManager{})

	assert.NoError(t, target.CloseConnection())
	assert.ErrorIs(t, target.Send([]byte("x")), errNoActiveRedirectionChannel)

	_, err := target.Receive()
	assert.ErrorIs(t, err, errNoActiveRedirectionChannel)
}

func TestCIRARedirectionSendAndReceive(t *testing.T) {
	target, ch, mgr := newConnectedTarget(t)

	ch.SetTXWindow(2)
	ch.SendWindowAdjust(10)

	require.NoError(t, target.Send([]byte("abcd")))
	waitFor(t, ch.windowEntered)

	payload := make([]byte, windowAdjustThreshold)
	ch.SendData(payload)

	data, err := target.Receive()
	require.NoError(t, err)
	assert.Equal(t, payload, data)
	waitFor(t, ch.receiveEntered)

	writes, _ := mgr.snapshot()
	require.Len(t, writes, 4) // writes[0] is the channel open from Connect
	assert.Equal(t, apf.BuildChannelDataBytes(testRecipientChannel, []byte("ab")), writes[1])
	assert.Equal(t, apf.BuildChannelDataBytes(testRecipientChannel, []byte("cd")), writes[2])
	assert.Equal(t, apf.BuildChannelWindowAdjustBytes(testRecipientChannel, windowAdjustThreshold), writes[3])
}

func TestCIRARedirectionErrorsWhileActive(t *testing.T) {
	target, ch, mgr := newConnectedTarget(t)
	target.timeout = time.Millisecond

	err := target.Send([]byte("x"))
	assert.ErrorContains(t, err, "timeout waiting for window adjust")
	waitFor(t, ch.windowEntered)

	_, err = target.Receive()
	assert.ErrorContains(t, err, "timeout waiting for data")
	waitFor(t, ch.receiveEntered)

	mgr.mu.Lock()
	mgr.writeErr = errTestWrite
	mgr.mu.Unlock()

	ch.SetTXWindow(1)
	assert.ErrorIs(t, target.Send([]byte("x")), errTestWrite)

	ch.SendData(make([]byte, windowAdjustThreshold))

	_, err = target.Receive()
	require.NoError(t, err)
	waitFor(t, ch.receiveEntered)

	require.NoError(t, target.CloseConnection())
}

// nonComparableChannel is a value type whose slice field makes == panic.
type nonComparableChannel struct {
	*APFChannel
	_ []byte
}

func TestAPFChannelStoreRejectsWriteAfterSetConnection(t *testing.T) {
	oldServer, oldPeer := net.Pipe()
	defer oldServer.Close()
	defer oldPeer.Close()

	store := NewAPFChannelStore(oldServer)
	channel := store.RegisterAPFChannel()

	newServer, newPeer := net.Pipe()
	defer newServer.Close()
	defer newPeer.Close()

	store.SetConnection(newServer)

	active, err := store.WriteToConnectionIfActive(channel.GetSenderChannel(), []byte("late"))
	require.NoError(t, err)
	assert.False(t, active)
}

func TestAPFChannelStoreRegistryAccessibleDuringWrite(t *testing.T) {
	server, peer := net.Pipe()
	defer server.Close()
	defer peer.Close()

	store := NewAPFChannelStore(server)
	channel := store.RegisterAPFChannel()
	writeDone := make(chan error, 1)

	go func() {
		active, err := store.WriteToConnectionIfActive(channel.GetSenderChannel(), []byte("data"))
		if !active && err == nil {
			writeDone <- errors.New("channel became inactive")

			return
		}

		writeDone <- err
	}()

	require.Eventually(t, func() bool {
		return store.GetChannel(channel.GetSenderChannel()) == channel
	}, testWait, time.Millisecond)

	buf := make([]byte, 4)
	_, err := peer.Read(buf)
	require.NoError(t, err)
	require.NoError(t, <-writeDone)
}

func TestAPFChannelStoreRejectsWriteAfterUnregister(t *testing.T) {
	server, peer := net.Pipe()
	defer server.Close()
	defer peer.Close()

	store := NewAPFChannelStore(server)
	channel := store.RegisterAPFChannel()

	readErr := make(chan error, 1)

	go func() {
		buf := make([]byte, 4)
		_, err := peer.Read(buf)
		readErr <- err
	}()

	active, err := store.WriteToConnectionIfActive(channel.GetSenderChannel(), []byte("data"))
	require.NoError(t, err)
	assert.True(t, active)
	require.NoError(t, <-readErr)

	store.UnregisterAPFChannel(channel.GetSenderChannel())

	active, err = store.WriteToConnectionIfActive(channel.GetSenderChannel(), []byte("late"))
	require.NoError(t, err)
	assert.False(t, active)
}

func TestCIRARedirectionNonComparableChannel(t *testing.T) {
	apfCh := NewAPFChannel(testSenderChannel)
	apfCh.SetRecipientChannel(testRecipientChannel)
	apfCh.SignalOpen(nil)

	mgr := &fakeManager{channel: nonComparableChannel{APFChannel: apfCh}}
	target := NewCIRARedirectionTarget(mgr)
	target.timeout = time.Millisecond

	require.NoError(t, target.Connect())

	assert.ErrorContains(t, target.Send([]byte("x")), "timeout waiting for window adjust")

	apfCh.SetTXWindow(1)
	require.NoError(t, target.Send([]byte("x")))

	apfCh.SendData(make([]byte, windowAdjustThreshold))

	_, err := target.Receive()
	require.NoError(t, err)

	require.NoError(t, target.CloseConnection())
	assertClosedOnce(t, mgr)
}

// noCancelChannel hides CancelWaits so CloseConnection cannot wake waiters.
type noCancelChannel struct {
	CIRAChannel
}

func TestCIRARedirectionCloseWaitsForInFlightData(t *testing.T) {
	target, ch, mgr := newConnectedTarget(t)
	ch.SetTXWindow(1)

	block := mgr.blockNextWrite()
	sendErr := make(chan error, 1)

	go func() { sendErr <- target.Send([]byte("x")) }()

	waitFor(t, block.entered)

	closeErr := make(chan error, 1)

	go func() { closeErr <- target.CloseConnection() }()

	waitFor(t, ch.cancelled)
	close(block.release)

	require.NoError(t, <-sendErr)
	require.NoError(t, <-closeErr)

	writes, _ := mgr.snapshot()
	require.Len(t, writes, 3)
	assert.Equal(t, apf.BuildChannelDataBytes(testRecipientChannel, []byte("x")), writes[1])
	assert.Equal(t, apf.BuildChannelCloseBytes(testRecipientChannel), writes[2])
}

func TestCIRARedirectionCloseWaitsForInFlightWindowAdjust(t *testing.T) {
	target, ch, mgr := newConnectedTarget(t)
	ch.SendData(make([]byte, windowAdjustThreshold))

	block := mgr.blockNextWrite()
	recvErr := make(chan error, 1)

	go func() {
		_, err := target.Receive()
		recvErr <- err
	}()

	waitFor(t, block.entered)
	waitFor(t, ch.receiveEntered)

	closeErr := make(chan error, 1)

	go func() { closeErr <- target.CloseConnection() }()

	waitFor(t, ch.cancelled)
	close(block.release)

	require.NoError(t, <-recvErr)
	require.NoError(t, <-closeErr)

	writes, _ := mgr.snapshot()
	require.Len(t, writes, 3)
	assert.Equal(t, apf.BuildChannelWindowAdjustBytes(testRecipientChannel, windowAdjustThreshold), writes[1])
	assert.Equal(t, apf.BuildChannelCloseBytes(testRecipientChannel), writes[2])
}

func TestCIRARedirectionNoDataAfterClose(t *testing.T) {
	sig := newSignalingChannel()
	sig.SignalOpen(nil)

	mgr := &fakeManager{channel: noCancelChannel{CIRAChannel: sig}}
	target := NewCIRARedirectionTarget(mgr)
	require.NoError(t, target.Connect())

	sendErr := make(chan error, 1)

	go func() { sendErr <- target.Send([]byte("x")) }()

	waitFor(t, sig.windowEntered)

	block := mgr.blockNextWrite()
	closeErr := make(chan error, 1)

	go func() { closeErr <- target.CloseConnection() }()

	waitFor(t, block.entered)
	sig.SendWindowAdjust(10)
	close(block.release)

	assert.ErrorIs(t, <-sendErr, errNoActiveRedirectionChannel)
	require.NoError(t, <-closeErr)

	writes, _ := mgr.snapshot()
	require.Len(t, writes, 2)
	assert.Equal(t, apf.BuildChannelCloseBytes(testRecipientChannel), writes[1])
}

// strictCloseChannel panics on a second Close, as a non-idempotent implementation may.
type strictCloseChannel struct {
	*APFChannel
	closes atomic.Int32
}

func (s *strictCloseChannel) Close() {
	if s.closes.Add(1) > 1 {
		panic("channel closed twice")
	}

	s.APFChannel.Close()
}

// closingManager closes the channel it owns on unregister, like APFChannelStore.
type closingManager struct {
	*fakeManager
}

func (m closingManager) UnregisterAPFChannel(senderChannel uint32) {
	m.fakeManager.UnregisterAPFChannel(senderChannel)
	m.channel.(interface{ Close() }).Close()
}

func TestCIRARedirectionManagerOwnsChannelClose(t *testing.T) {
	apfCh := NewAPFChannel(testSenderChannel)
	apfCh.SetRecipientChannel(testRecipientChannel)
	apfCh.SignalOpen(nil)

	ch := &strictCloseChannel{APFChannel: apfCh}
	mgr := closingManager{fakeManager: &fakeManager{channel: ch}}
	target := NewCIRARedirectionTarget(mgr)
	require.NoError(t, target.Connect())

	recvErr := make(chan error, 1)

	go func() {
		_, err := target.Receive()
		recvErr <- err
	}()

	require.NotPanics(t, func() { require.NoError(t, target.CloseConnection()) })
	assert.ErrorIs(t, <-recvErr, errNoActiveRedirectionChannel)
	assert.Equal(t, int32(1), ch.closes.Load())
	assertClosedOnce(t, mgr.fakeManager)
}

func TestCIRARedirectionConnectReusesActiveChannel(t *testing.T) {
	target, _, mgr := newConnectedTarget(t)

	require.NoError(t, target.Connect())

	writes, unregistered := mgr.snapshot()
	assert.Len(t, writes, 1)
	assert.Empty(t, unregistered)
	assert.Equal(t, 1, mgr.registered)

	require.NoError(t, target.CloseConnection())
	assertClosedOnce(t, mgr)
}

func TestCIRARedirectionConnectReplacesManagerClosedChannel(t *testing.T) {
	target, oldCh, mgr := newConnectedTarget(t)
	oldCh.Close()

	newCh := NewAPFChannel(testSenderChannel + 1)
	newCh.SetRecipientChannel(testRecipientChannel + 1)
	newCh.SignalOpen(nil)

	mgr.mu.Lock()
	mgr.channel = newCh
	mgr.mu.Unlock()

	require.NoError(t, target.Connect())
	assert.Same(t, newCh, target.activeConn().ch)

	writes, unregistered := mgr.snapshot()
	require.Len(t, writes, 3)
	assert.Equal(t, apf.BuildChannelCloseBytes(testRecipientChannel), writes[1])
	openMsg := apf.ChannelOpenPort(testSenderChannel+1, ciraRedirectionPort)
	assert.Equal(t, openMsg.Bytes(), writes[2])
	assert.Equal(t, []uint32{testSenderChannel}, unregistered)
}

// handshakeChannel reports when Connect is waiting for the open confirmation.
type handshakeChannel struct {
	*APFChannel
	openEntered chan struct{}
}

func (h *handshakeChannel) WaitForOpen(timeout time.Duration) error {
	h.openEntered <- struct{}{}

	return h.APFChannel.WaitForOpen(timeout)
}

func TestCIRARedirectionCloseDuringConnect(t *testing.T) {
	apfCh := NewAPFChannel(testSenderChannel)
	ch := &handshakeChannel{APFChannel: apfCh, openEntered: make(chan struct{}, 1)}
	mgr := &fakeManager{channel: ch}
	target := NewCIRARedirectionTarget(mgr)

	connectErr := make(chan error, 1)

	go func() { connectErr <- target.Connect() }()

	waitFor(t, ch.openEntered)
	require.NoError(t, target.CloseConnection())

	apfCh.SetRecipientChannel(testRecipientChannel)
	apfCh.SignalOpen(nil)

	err := <-connectErr
	require.ErrorIs(t, err, errRedirectionConnectAborted)
	require.ErrorIs(t, err, errNoActiveRedirectionChannel)

	assert.Nil(t, target.activeConn())
	assert.ErrorIs(t, target.Send([]byte("x")), errNoActiveRedirectionChannel)
	assertClosedOnce(t, mgr)
}

func TestCIRARedirectionReconnectWhileAbandonedOpenPending(t *testing.T) {
	first := &handshakeChannel{APFChannel: NewAPFChannel(testSenderChannel), openEntered: make(chan struct{}, 1)}
	mgr := &fakeManager{channel: first}
	target := NewCIRARedirectionTarget(mgr)

	firstErr := make(chan error, 1)

	go func() { firstErr <- target.Connect() }()

	waitFor(t, first.openEntered)
	require.NoError(t, target.CloseConnection())

	second := NewAPFChannel(testSenderChannel + 1)
	second.SetRecipientChannel(testRecipientChannel + 1)
	second.SignalOpen(nil)

	mgr.mu.Lock()
	mgr.channel = second
	mgr.mu.Unlock()

	require.NoError(t, target.Connect())
	assert.Same(t, second, target.activeConn().ch)

	first.SetRecipientChannel(testRecipientChannel)
	first.SignalOpen(nil)

	require.ErrorIs(t, <-firstErr, errRedirectionConnectAborted)
	assert.Same(t, second, target.activeConn().ch)

	writes, unregistered := mgr.snapshot()
	require.Len(t, writes, 3)
	assert.Equal(t, apf.BuildChannelCloseBytes(testRecipientChannel), writes[2])
	assert.Equal(t, []uint32{testSenderChannel}, unregistered)
}

func TestCIRARedirectionCloseDuringStaleCleanup(t *testing.T) {
	target, oldCh, mgr := newConnectedTarget(t)
	oldCh.Close()

	newCh := NewAPFChannel(testSenderChannel + 1)
	newCh.SignalOpen(nil)

	mgr.mu.Lock()
	mgr.channel = newCh
	mgr.mu.Unlock()

	block := mgr.blockNextWrite()
	connectErr := make(chan error, 1)

	go func() { connectErr <- target.Connect() }()

	waitFor(t, block.entered)
	require.NoError(t, target.CloseConnection())
	close(block.release)

	require.ErrorIs(t, <-connectErr, errRedirectionConnectAborted)
	assert.Nil(t, target.activeConn())

	writes, unregistered := mgr.snapshot()
	require.Len(t, writes, 2)
	assert.Equal(t, apf.BuildChannelCloseBytes(testRecipientChannel), writes[1])
	assert.Equal(t, []uint32{testSenderChannel, testSenderChannel + 1}, unregistered)
}

func TestAPFChannelCancelWaits(t *testing.T) {
	ch := &APFChannel{}

	ch.CancelWaits()
	ch.CancelWaits()

	_, err := ch.ReceiveData(testWait)
	require.ErrorIs(t, err, errAPFChannelWaitCancelled)

	_, err = ch.ReceiveWindowAdjust(testWait)
	require.ErrorIs(t, err, errAPFChannelWaitCancelled)

	assert.False(t, ch.IsClosed())
}

func TestCIRARedirectionConnectFailures(t *testing.T) {
	ch := NewAPFChannel(testSenderChannel)
	mgr := &fakeManager{channel: ch, writeErr: errTestWrite}

	err := NewCIRARedirectionTarget(mgr).Connect()
	require.ErrorIs(t, err, errTestWrite)

	mgr = &fakeManager{channel: NewAPFChannel(testSenderChannel)}
	target := NewCIRARedirectionTarget(mgr)
	target.timeout = time.Millisecond

	require.ErrorContains(t, target.Connect(), "timeout waiting for channel open")

	_, unregistered := mgr.snapshot()
	assert.Equal(t, []uint32{testSenderChannel}, unregistered)
}

func TestAPFChannelCloseWakesStructLiteralWindowWait(t *testing.T) {
	ch := &APFChannel{}
	errCh := make(chan error, 1)

	go func() {
		_, err := ch.ReceiveWindowAdjust(testWait)
		errCh <- err
	}()

	require.Eventually(t, func() bool {
		ch.mu.Lock()
		defer ch.mu.Unlock()

		return ch.done != nil
	}, testWait, time.Millisecond)

	ch.Close()

	select {
	case err := <-errCh:
		assert.ErrorContains(t, err, "channel closed")
	case <-time.After(testWait):
		t.Fatal("ReceiveWindowAdjust did not wake after Close")
	}
}

func TestAPFChannelReceiveWindowAdjustRejectsBufferedCreditAfterClose(t *testing.T) {
	ch := NewAPFChannel(testSenderChannel)
	ch.SendWindowAdjust(10)
	ch.Close()

	bytes, err := ch.ReceiveWindowAdjust(testWait)
	assert.Zero(t, bytes)
	assert.ErrorContains(t, err, "channel closed")

	ch.SendWindowAdjust(20)
	bytes, err = ch.ReceiveWindowAdjust(testWait)
	assert.Zero(t, bytes)
	assert.ErrorContains(t, err, "channel closed")
}

func TestAPFChannelSendDataConcurrentWithClose(t *testing.T) {
	ch := NewAPFChannel(testSenderChannel)

	var wg sync.WaitGroup

	for range 8 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for range 100 {
				ch.SendData([]byte("x"))
			}
		}()
	}

	ch.Close()
	ch.Close()
	wg.Wait()

	_, err := ch.ReceiveWindowAdjust(testWait)
	assert.ErrorContains(t, err, "channel closed")
}
