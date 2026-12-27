package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"
)

// Inbound listeners: the server asks this bridge to open a local TCP port (a
// forward mapping whose far end is this bridge). Every accepted connection is
// announced to the server as a stream_open naming that port; the server dials
// the mapping's target (an address in ITS own network) and pumps bytes back.
//
// The bridge never decides what to dial here: it only says "someone connected
// to port N" and the server answers from its stored mapping. So the wires are:
//
//	bridge → server  stream_open  {stream_id, port}        (a connection arrived)
//	server → bridge  stream_ready {stream_id, ok, error}   (target dialed)
//	bridge → server  stream_data / stream_close / stream_credit  (as usual)
//
// Once ready, the connection is pumped exactly like a dialed one: the bridge
// sends what it reads and writes what the server forwards.

type listenManager struct {
	st *streams
	mu sync.Mutex
	ln map[int]net.Listener
}

// activeMgr is the manager of the current device connection. Commands arrive on
// the read loop of the same connection, so a package variable keeps
// handleCommand's signature (and its tests) unchanged.
var activeMgr struct {
	mu sync.Mutex
	m  *listenManager
}

func setActiveListenManager(m *listenManager) {
	activeMgr.mu.Lock()
	activeMgr.m = m
	activeMgr.mu.Unlock()
}

// activeListener returns the current manager, or a throwaway one when no
// connection is up (a listen command then binds nothing it could serve).
func activeListener() *listenManager {
	activeMgr.mu.Lock()
	defer activeMgr.mu.Unlock()
	if activeMgr.m != nil {
		return activeMgr.m
	}
	return &listenManager{ln: map[int]net.Listener{}}
}

func newListenManager(st *streams) *listenManager {
	return &listenManager{st: st, ln: map[int]net.Listener{}}
}

// start binds 127.0.0.1:port and starts accepting. Re-listening an already open
// port is a no-op (the server re-issues listen after a reconnect).
func (m *listenManager) start(ctx context.Context, port int) error {
	if port <= 0 || port > 65535 {
		return fmt.Errorf("invalid port %d", port)
	}
	m.mu.Lock()
	if _, ok := m.ln[port]; ok {
		m.mu.Unlock()
		return nil
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		m.mu.Unlock()
		return err
	}
	m.ln[port] = ln
	m.mu.Unlock()
	go m.acceptLoop(ctx, port, ln)
	return nil
}

// stop closes the listener for port (idempotent).
func (m *listenManager) stop(port int) {
	m.mu.Lock()
	ln, ok := m.ln[port]
	if ok {
		delete(m.ln, port)
	}
	m.mu.Unlock()
	if ok {
		_ = ln.Close()
		// Connections accepted but never confirmed are dropped too.
		m.st.dropByListenPort(port)
	}
}

// stopAll closes every listener (device socket died).
func (m *listenManager) stopAll() {
	m.mu.Lock()
	all := m.ln
	m.ln = map[int]net.Listener{}
	m.mu.Unlock()
	for _, ln := range all {
		_ = ln.Close()
	}
	m.st.dropAllInbound()
}

func (m *listenManager) acceptLoop(ctx context.Context, port int, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go m.handleConn(ctx, conn, port)
	}
}

// handleConn announces one accepted connection to the server and pumps bytes
// until either side ends.
func (m *listenManager) handleConn(_ context.Context, conn net.Conn, listenPort int) {
	id := newBridgeStreamID()
	if !m.st.registerInbound(id, conn, listenPort) {
		_ = conn.Close()
		return
	}
	// Wait for the server's answer (stream_ready arrives on the read loop).
	if !m.st.waitReady(id, 15*time.Second) {
		m.st.drop(id)
		return
	}
	go m.st.pump(id, m.st.stream(id))
}

func newBridgeStreamID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("s%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// cmdListen handles the server's `listen` command.
func cmdListen(ctx context.Context, mgr *listenManager, cmd wsCommand) wsReply {
	if err := mgr.start(ctx, cmd.Port); err != nil {
		raw, _ := json.Marshal(map[string]any{"error": err.Error()})
		return wsReply{ID: cmd.ID, OK: false, Error: err.Error(), Result: raw}
	}
	return wsReply{ID: cmd.ID, OK: true}
}

// cmdUnlisten handles the server's `unlisten` command.
func cmdUnlisten(mgr *listenManager, cmd wsCommand) wsReply {
	mgr.stop(cmd.Port)
	return wsReply{ID: cmd.ID, OK: true}
}
