package browserproxy

import (
	"encoding/json"
	"net"
	"strconv"
	"testing"
	"time"
)

// echoServer 起一个回显 TCP 服务，返回它的端口。
func echoServer(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				buf := make([]byte, 4096)
				for {
					n, err := c.Read(buf)
					if n > 0 {
						_, _ = c.Write(buf[:n])
					}
					if err != nil {
						return
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// 一条隧道：open → ready → 数据双向 → close。
func TestHub_EchoRoundTrip(t *testing.T) {
	h := NewHub()
	port := echoServer(t)

	frames := make(chan Frame, 128)
	send := func(f Frame) bool {
		frames <- f
		return true
	}
	h.Open("dev-1", "dev-1", "t1", "127.0.0.1", port, send)

	ready := waitFrame(t, frames, func(f Frame) bool { return f.Type == FrameReady })
	if !ready.OK {
		t.Fatalf("ready not ok: %+v", ready)
	}

	h.Deliver("dev-1", "t1", []byte("ping"))
	// 回显数据与 credit 帧的先后没有保证：两个都要收到。
	var echoed []byte
	credited := 0
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && (echoed == nil || credited == 0) {
		select {
		case f := <-frames:
			if f.Type == FrameData && len(f.Data) > 0 {
				echoed = append(echoed, f.Data...)
			}
			if f.Type == FrameCredit {
				credited += f.Bytes
			}
		case <-time.After(50 * time.Millisecond):
		}
	}
	if string(echoed) != "ping" {
		t.Fatalf("echo = %q, want ping", echoed)
	}
	if credited != 4 {
		t.Fatalf("credit = %d, want 4", credited)
	}

	h.CloseFromDevice("dev-1", "t1")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h.Active() == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("tunnel still active after close: %d", h.Active())
}

// 别的设备不能往这条隧道里灌数据 / 关它。
func TestHub_OtherDeviceCannotTouchTunnel(t *testing.T) {
	h := NewHub()
	port := echoServer(t)
	frames := make(chan Frame, 16)
	h.Open("dev-1", "dev-1", "t1", "127.0.0.1", port, func(f Frame) bool { frames <- f; return true })
	waitFrame(t, frames, func(f Frame) bool { return f.Type == FrameReady })

	h.Deliver("dev-2", "t1", []byte("intrusion"))
	select {
	case f := <-frames:
		if f.Type == FrameData && string(f.Data) == "intrusion" {
			t.Fatal("another device injected data into the tunnel")
		}
	case <-time.After(200 * time.Millisecond):
	}
	h.CloseFromDevice("dev-2", "t1")
	if h.Active() != 1 {
		t.Fatalf("another device closed the tunnel: active=%d", h.Active())
	}
	h.Close()
}

// 拨号失败：回一条 ok=false 的 ready，并把它从表里摘掉。
func TestHub_DialFailure(t *testing.T) {
	h := NewHub()
	// 127.0.0.1:1 没有服务在听，必然拒绝连接（不依赖「刚释放的端口」这种
	// 会被别的进程重新绑上的偶发状态）。
	port := 1

	frames := make(chan Frame, 8)
	h.Open("dev-1", "dev-1", "t1", "127.0.0.1", port, func(f Frame) bool { frames <- f; return true })
	ready := waitFrame(t, frames, func(f Frame) bool { return f.Type == FrameReady })
	if ready.OK {
		t.Fatal("ready should be false for a refused dial")
	}
	if ready.Error == "" {
		t.Fatal("expected an error message")
	}
	if h.Active() != 0 {
		t.Fatalf("failed tunnel left in the table: %d", h.Active())
	}
}

// 并发上限：到顶后新隧道被拒。
func TestHub_LimitPerDevice(t *testing.T) {
	h := NewHub()
	port := echoServer(t)
	frames := make(chan Frame, 1024)
	send := func(f Frame) bool { frames <- f; return true }
	for i := 0; i < maxTunnelsPerDevice; i++ {
		h.Open("dev-1", "dev-1", "t"+strconv.Itoa(i), "127.0.0.1", port, send)
	}
	h.Open("dev-1", "dev-1", "overflow", "127.0.0.1", port, send)
	// 收 ready 帧：最后一条应该是 ok=false 的拒绝。
	rejected := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !rejected {
		select {
		case f := <-frames:
			if f.Type == FrameReady && !f.OK && f.TunnelID == "overflow" {
				rejected = true
			}
		case <-time.After(50 * time.Millisecond):
		}
	}
	if !rejected {
		t.Fatal("expected the tunnel beyond the per-device cap to be refused")
	}
	h.Close()
}

// 非法参数不开隧道，但要回一条拒绝帧（否则客户端会一直等 ready）。
func TestHub_InvalidOpenRefused(t *testing.T) {
	h := NewHub()
	frames := make(chan Frame, 8)
	send := func(f Frame) bool { frames <- f; return true }
	h.Open("dev-1", "dev-1", "t1", "", 80, send)
	h.Open("dev-1", "dev-1", "t2", "127.0.0.1", 0, send)
	h.Open("dev-1", "dev-1", "t3", "127.0.0.1", 70000, send)
	for i := 0; i < 3; i++ {
		f := waitFrame(t, frames, func(f Frame) bool { return f.Type == FrameReady })
		if f.OK {
			t.Fatalf("invalid open was accepted: %+v", f)
		}
		if f.Error == "" {
			t.Fatalf("refusal has no reason: %+v", f)
		}
	}
	if h.Active() != 0 {
		t.Fatalf("invalid opens created tunnels: %d", h.Active())
	}
}

// 拒绝帧里的 ok:false 必须真的序列化出来（omitempty 会把它吞掉，桌面端
// 就分辨不出「被拒」和「成功」）。
func TestFrame_RefusalCarriesExplicitFalse(t *testing.T) {
	raw, err := json.Marshal(Frame{Type: FrameReady, TunnelID: "t1", OK: false, Error: "limit"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	ok, present := m["ok"]
	if !present {
		t.Fatalf("ok field dropped from a refusal frame: %s", raw)
	}
	if ok != false {
		t.Fatalf("ok = %v, want false", ok)
	}
}

// CloseOwner 只关那一次连接建的隧道：设备重连后，旧连接的清理不能顺手关掉
// 新连接的隧道。
func TestHub_CloseOwnerScopedToConnection(t *testing.T) {
	h := NewHub()
	port := echoServer(t)
	frames := make(chan Frame, 32)
	send := func(f Frame) bool { frames <- f; return true }
	h.Open("dev-1", "conn-1", "t1", "127.0.0.1", port, send)
	h.Open("dev-1", "conn-2", "t2", "127.0.0.1", port, send)
	// 两条 ready 的先后不确定：一起收（waitFrame 会吃掉不匹配的帧）。
	seen := map[string]bool{}
	for time.Now().Before(time.Now().Add(3*time.Second)) && len(seen) < 2 {
		select {
		case f := <-frames:
			if f.Type == FrameReady && f.OK {
				seen[f.TunnelID] = true
			}
		case <-time.After(50 * time.Millisecond):
		}
	}
	if len(seen) < 2 {
		t.Fatalf("ready not seen for both tunnels: %v", seen)
	}

	h.CloseOwner("conn-1")
	if h.Active() != 1 {
		t.Fatalf("active after CloseOwner = %d, want 1 (the new connection's tunnel)", h.Active())
	}
	h.CloseOwner("conn-2")
	if h.Active() != 0 {
		t.Fatalf("active after second CloseOwner = %d, want 0", h.Active())
	}
}

// 设备 → 目标的队列溢出：隧道要从表里摘掉（否则永久占住并发上限）。
func TestHub_DeliverOverflowRemovesTunnel(t *testing.T) {
	h := NewHub()
	// 一个只收不回的监听：服务端 dial 成功后 pump 起来，写侧不消费也没关系，
	// 这里要的是 Deliver 的队列先被灌满。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	frames := make(chan Frame, 64)
	h.Open("dev-1", "dev-1", "t1", "127.0.0.1", port, func(f Frame) bool { frames <- f; return true })
	waitFrame(t, frames, func(f Frame) bool { return f.Type == FrameReady && f.OK })

	// fromDevice 的容量是 32：灌 200 块一定会溢出。
	for i := 0; i < 200; i++ {
		h.Deliver("dev-1", "t1", []byte("xxxxxxxxxxxxxxxx"))
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h.Active() == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("overflowed tunnel left in the table: active=%d", h.Active())
}

func waitFrame(t *testing.T, ch <-chan Frame, pred func(Frame) bool) Frame {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case f := <-ch:
			if pred(f) {
				return f
			}
		case <-deadline:
			t.Fatal("timed out waiting for a frame")
		}
	}
}
