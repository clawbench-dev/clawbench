package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"testing"
	"time"
)

// listen_coverage_test.go 补齐 inbound 监听管理器（listen.go）与 inbound stream
// （stream.go）的覆盖：绑定/接受/停止、stream_ready 握手、上限、按端口丢弃
// 以及 activeListener 回落。全部用本机 127.0.0.1 回环端口，不碰外网。

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestListenManagerStartAcceptsAndStops(t *testing.T) {
	sock := &fakeDeviceSocket{}
	st := newStreamsWithSender(sock.send)
	defer st.closeAll()
	m := newListenManager(st)

	for _, bad := range []int{0, -1, 65536} {
		if err := m.start(context.Background(), bad); err == nil {
			t.Fatalf("port %d must be rejected", bad)
		}
	}

	port := freeTCPPort(t)
	if err := m.start(context.Background(), port); err != nil {
		t.Fatalf("start: %v", err)
	}
	// 同一端口重复 listen 是幂等 no-op。
	if err := m.start(context.Background(), port); err != nil {
		t.Fatalf("re-start: %v", err)
	}

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	client, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial listener: %v", err)
	}

	// 接受的连接被宣告为 stream_open，带监听端口。
	waitUntil(t, "stream_open frame", func() bool { return len(sock.of(frameOpen)) == 1 })
	open := sock.of(frameOpen)[0]
	if open.StreamID == "" || open.Port != port {
		t.Fatalf("unexpected stream_open: %+v", open)
	}

	// 服务端确认目标已拨通 → 进入 pump。
	st.dispatch(context.Background(), streamFrame{Type: frameReady, StreamID: open.StreamID, OK: true})
	waitUntil(t, "inbound stream ready", func() bool {
		cs := st.stream(open.StreamID)
		if cs == nil {
			return false
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		return cs.ready
	})

	// 客户端写入 → pump 以 stream_data 发回。
	if _, err := client.Write([]byte("hello")); err != nil {
		t.Fatalf("client write: %v", err)
	}
	waitUntil(t, "stream_data from accepted conn", func() bool { return len(sock.of(frameData)) > 0 })
	if got := string(sock.of(frameData)[0].Data); got != "hello" {
		t.Fatalf("pump sent %q, want hello", got)
	}

	// 客户端关闭 → pump 发 stream_close 并丢弃流。
	_ = client.Close()
	waitUntil(t, "stream_close after client EOF", func() bool { return len(sock.of(frameClose)) == 1 })
	waitUntil(t, "stream dropped", func() bool { return st.stream(open.StreamID) == nil })

	// 停止：监听关闭、重复停止幂等。
	m.stop(port)
	m.stop(port)
	m.stop(port + 1) // 从未监听的端口也是 no-op
	m.mu.Lock()
	left := len(m.ln)
	m.mu.Unlock()
	if left != 0 {
		t.Fatalf("stop left %d listeners", left)
	}
	if c, err := net.DialTimeout("tcp", addr, 500*time.Millisecond); err == nil {
		_ = c.Close()
		t.Fatal("dial after stop must fail")
	}
}

func TestListenManagerStartBindFailure(t *testing.T) {
	sock := &fakeDeviceSocket{}
	st := newStreamsWithSender(sock.send)
	m := newListenManager(st)

	// 占住一个端口，再让 start 去绑同一个端口 → 返回错误且不登记。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	if err := m.start(context.Background(), port); err == nil {
		t.Fatal("binding an occupied port must fail")
	}
	m.mu.Lock()
	n := len(m.ln)
	m.mu.Unlock()
	if n != 0 {
		t.Fatalf("failed bind must not register a listener: %d", n)
	}
}

func TestListenStopDropsInboundStreamsOfThatPort(t *testing.T) {
	sock := &fakeDeviceSocket{}
	st := newStreamsWithSender(sock.send)
	defer st.closeAll()
	m := newListenManager(st)

	port := freeTCPPort(t)
	if err := m.start(context.Background(), port); err != nil {
		t.Fatalf("start: %v", err)
	}

	a, b := net.Pipe()
	defer b.Close()
	if !st.registerInbound("in-1", a, port) {
		t.Fatal("registerInbound must succeed")
	}
	a2, b2 := net.Pipe()
	defer b2.Close()
	if !st.registerInbound("in-2", a2, port+1) {
		t.Fatal("registerInbound must succeed")
	}

	m.stop(port)
	if st.stream("in-1") != nil {
		t.Fatal("stop must drop streams of that listen port")
	}
	if st.stream("in-2") == nil {
		t.Fatal("stop must not drop streams of another port")
	}

	m.stopAll()
	if st.stream("in-2") != nil {
		t.Fatal("stopAll must drop all inbound streams")
	}
	m.mu.Lock()
	left := len(m.ln)
	m.mu.Unlock()
	if left != 0 {
		t.Fatalf("stopAll left %d listeners", left)
	}
}

func TestListenHandleConnReadyFalseDropsConn(t *testing.T) {
	sock := &fakeDeviceSocket{}
	st := newStreamsWithSender(sock.send)
	defer st.closeAll()
	m := newListenManager(st)

	a, b := net.Pipe()
	defer b.Close()
	done := make(chan struct{})
	go func() {
		m.handleConn(context.Background(), a, 4242)
		close(done)
	}()

	waitUntil(t, "stream_open", func() bool { return len(sock.of(frameOpen)) == 1 })
	id := sock.of(frameOpen)[0].StreamID
	st.dispatch(context.Background(), streamFrame{Type: frameReady, StreamID: id, OK: false})

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("handleConn must return after ready ok=false")
	}
	if st.stream(id) != nil {
		t.Fatal("stream must be dropped after ready ok=false")
	}
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := b.Read(make([]byte, 1)); err == nil {
		t.Fatal("accepted conn must be closed when the server refuses")
	}
}

func TestListenHandleConnCapClosesConn(t *testing.T) {
	sock := &fakeDeviceSocket{}
	st := newStreamsWithSender(sock.send)
	st.mu.Lock()
	for i := 0; i < maxBridgeStreams; i++ {
		st.open[fmt.Sprintf("fill-%d", i)] = &connStream{done: make(chan struct{})}
	}
	st.mu.Unlock()
	defer st.closeAll()
	m := newListenManager(st)

	a, b := net.Pipe()
	defer b.Close()
	m.handleConn(context.Background(), a, 1234)
	if len(sock.of(frameOpen)) != 0 {
		t.Fatal("no stream_open must be sent when the cap is reached")
	}
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := b.Read(make([]byte, 1)); err == nil {
		t.Fatal("conn must be closed when the cap is reached")
	}
}

func TestRegisterInboundWriteFailureDropsSlot(t *testing.T) {
	st := newStreamsWithSender(func(f streamFrame) error {
		if f.Type == frameOpen {
			return errors.New("send failed")
		}
		return nil
	})
	a, b := net.Pipe()
	defer b.Close()
	if st.registerInbound("wf", a, 80) {
		t.Fatal("registerInbound must fail when the open frame cannot be sent")
	}
	if st.stream("wf") != nil {
		t.Fatal("failed announce must drop the slot")
	}
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := b.Read(make([]byte, 1)); err == nil {
		t.Fatal("failed announce must close the accepted conn")
	}
}

func TestStreamsWaitReadyPaths(t *testing.T) {
	sock := &fakeDeviceSocket{}
	st := newStreamsWithSender(sock.send)
	defer st.closeAll()

	// 未知 id。
	if st.waitReady("ghost", 10*time.Millisecond) {
		t.Fatal("unknown id must not be ready")
	}

	// 出站（拨号）流没有 readyCh。
	st.mu.Lock()
	st.open["dialed"] = &connStream{id: "dialed", done: make(chan struct{})}
	st.mu.Unlock()
	if st.waitReady("dialed", 10*time.Millisecond) {
		t.Fatal("dialed stream has no ready channel")
	}
	st.drop("dialed")

	// 超时：服务端一直不回 stream_ready。
	a, b := net.Pipe()
	defer b.Close()
	if !st.registerInbound("t1", a, 9) {
		t.Fatal("registerInbound must succeed")
	}
	if st.waitReady("t1", 10*time.Millisecond) {
		t.Fatal("no answer must time out as not ready")
	}
	st.drop("t1")

	// done 关闭（流被丢弃）→ 立即结束等待。
	closed := &connStream{id: "closed", done: make(chan struct{}), readyCh: make(chan bool, 1)}
	close(closed.done)
	st.mu.Lock()
	st.open["closed"] = closed
	st.mu.Unlock()
	if st.waitReady("closed", time.Second) {
		t.Fatal("closed stream must stop waiting")
	}
	// done 已经手动关闭过，直接从表里摘掉（drop 会再 close 一次）。
	st.mu.Lock()
	delete(st.open, "closed")
	st.mu.Unlock()

	// stream_ready ok=false。
	a2, b2 := net.Pipe()
	defer b2.Close()
	if !st.registerInbound("no", a2, 9) {
		t.Fatal("registerInbound must succeed")
	}
	st.dispatch(context.Background(), streamFrame{Type: frameReady, StreamID: "no", OK: false})
	if st.waitReady("no", time.Second) {
		t.Fatal("ready ok=false must not be ready")
	}
	st.drop("no")

	// stream_ready ok=true，且重复的 ready 帧不会阻塞读循环。
	a3, b3 := net.Pipe()
	defer b3.Close()
	if !st.registerInbound("ok", a3, 9) {
		t.Fatal("registerInbound must succeed")
	}
	st.dispatch(context.Background(), streamFrame{Type: frameReady, StreamID: "ok", OK: true})
	st.dispatch(context.Background(), streamFrame{Type: frameReady, StreamID: "ok", OK: false})
	if !st.waitReady("ok", time.Second) {
		t.Fatal("ready ok=true must be ready")
	}
	st.mu.Lock()
	ready := st.open["ok"].ready
	st.mu.Unlock()
	if !ready {
		t.Fatal("ready flag must be set")
	}
	st.drop("ok")
}

func TestStreamsDropByListenPortAndAllInbound(t *testing.T) {
	st := newStreamsWithSender((&fakeDeviceSocket{}).send)
	defer st.closeAll()

	openInbound := func(id string, listenPort int) {
		a, b := net.Pipe()
		t.Cleanup(func() { _ = b.Close() })
		if !st.registerInbound(id, a, listenPort) {
			t.Fatalf("registerInbound %s", id)
		}
	}
	openInbound("p7-a", 7000)
	openInbound("p7-b", 7000)
	openInbound("p8", 7001)
	// 拨号流（listenPort 0）不算 inbound。
	st.mu.Lock()
	st.open["dial"] = &connStream{id: "dial", done: make(chan struct{})}
	st.mu.Unlock()

	st.dropByListenPort(7000)
	if st.stream("p7-a") != nil || st.stream("p7-b") != nil {
		t.Fatal("dropByListenPort must drop every stream of that port")
	}
	if st.stream("p8") == nil || st.stream("dial") == nil {
		t.Fatal("dropByListenPort must leave other streams alone")
	}

	st.dropAllInbound()
	if st.stream("p8") != nil {
		t.Fatal("dropAllInbound must drop inbound streams")
	}
	if st.stream("dial") == nil {
		t.Fatal("dropAllInbound must keep dialed streams")
	}
}

func TestHandleCommandListenAndUnlisten(t *testing.T) {
	// activeListener 在没有连接时回落到一个临时管理器。
	activeMgr.mu.Lock()
	prev := activeMgr.m
	activeMgr.mu.Unlock()
	t.Cleanup(func() { setActiveListenManager(prev) })
	setActiveListenManager(nil)
	if got := activeListener(); got == nil || len(got.ln) != 0 {
		t.Fatalf("activeListener fallback = %+v", got)
	}

	// 无连接时 listen 非法端口：报错并带上 result，不绑定任何端口。
	reply := handleCommand(context.Background(), wsCommand{ID: "l0", Type: "listen", Port: 0})
	if reply.ID != "l0" || reply.OK || reply.Error == "" || len(reply.Result) == 0 {
		t.Fatalf("invalid listen must fail with a result: %+v", reply)
	}

	// 有连接时：listen 绑定端口、unlisten 关掉它。
	sock := &fakeDeviceSocket{}
	st := newStreamsWithSender(sock.send)
	defer st.closeAll()
	m := newListenManager(st)
	setActiveListenManager(m)

	port := freeTCPPort(t)
	reply = handleCommand(context.Background(), wsCommand{ID: "l1", Type: "listen", Port: port})
	if reply.ID != "l1" || !reply.OK || reply.Error != "" {
		t.Fatalf("listen reply = %+v", reply)
	}
	m.mu.Lock()
	_, bound := m.ln[port]
	m.mu.Unlock()
	if !bound {
		t.Fatal("listen must bind the port")
	}

	reply = handleCommand(context.Background(), wsCommand{ID: "u1", Type: "unlisten", Port: port})
	if reply.ID != "u1" || !reply.OK {
		t.Fatalf("unlisten reply = %+v", reply)
	}
	m.mu.Lock()
	left := len(m.ln)
	m.mu.Unlock()
	if left != 0 {
		t.Fatalf("unlisten left %d listeners", left)
	}
}
