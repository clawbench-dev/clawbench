package delegate

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/plugins"
	"clawbench/internal/store"
)

var (
	current   atomic.Pointer[engine]
	ready     = make(chan struct{})
	readyOnce sync.Once
)

// Ready releases recovery after the HTTP listener and MCP token are prepared.
func Ready() { readyOnce.Do(func() { close(ready) }) }

// Wake schedules both explicitly delegated work and private member messages.
func Wake() {
	if e := current.Load(); e != nil {
		select {
		case e.wake <- struct{}{}:
		default:
		}
	}
}

// Runtime is wired by the composition root to avoid adding a service importer.
type Runtime struct {
	Claim        func(string) (context.Context, bool)
	Finish       func(context.Context, string) bool
	Cancel       func(string) bool
	ShuttingDown func() bool
	InitialState func(string, string, string, map[string]string) (string, error)
	NextNumber   func(string, string) (int, error)
	Running      func(string) bool
	Pause        func(string) bool
	ResumeQueue  func(string) bool
	Changed      func(string)
	Chat         func(context.Context, string, string, string, func() (string, string, string, string, error))
	Run          func(context.Context, Turn) TurnResult
	HardDelete   func(*sql.Tx, string) error
	CloseMember  func(string)
	Enqueue      func(lead, project, backend, agent, queueID, message string) error
}

type Turn struct {
	Session, Project, Workspace, Backend, Agent, Model, Effort, Mode, Prompt, Message string
}

type TurnResult struct {
	MsgID                                         int64
	CancelReason, StopReason, Err, AbnormalReason string
	Asked, ReceivedTerminal, Empty                bool
}

var runtime Runtime

func Wire(r Runtime) { runtime = r }

func Register() {
	plugins.Register(&plugins.Plugin{
		ID: "delegate", DefaultOn: true, APIPrefixes: []string{"/api/delegate/"},
		MountRoutes: mountRoutes,
		Start: func(model.Config) {
			e := newEngine()
			if !current.CompareAndSwap(nil, e) {
				e.cancel()
				return
			}
			if err := recoverTasks(); err != nil {
				slog.Error("delegate: recover tasks", "err", err)
				e.cancel()
			}
			go e.loop(ready)
		},
		Stop: func() {
			if e := current.Load(); e != nil {
				e.cancel()
				<-e.finished
				current.CompareAndSwap(e, nil)
			}
		},
	})
}

type engine struct {
	ctx             context.Context
	cancel          context.CancelFunc
	finished        chan struct{}
	stops           chan stopRequest
	controls        chan controlRequest
	sendMu          sync.Mutex // approval delivery and group pause share this boundary
	completed       chan string
	wake            chan struct{} // a batch was submitted
	workers         sync.WaitGroup
	active          map[string]*runningTask // scheduler goroutine only
	approvalMu      sync.Mutex
	approvals       map[string]*approval
	denied          sync.Map
	turns           sync.Map          // member session -> context of its running task
	undelivered     map[string]string // batch -> last delivery error; scheduler goroutine only
	runTurn         func(context.Context, Turn) TurnResult
	enqueue         func(lead, project, backend, agent, queueID, message string) error
	approvalTimeout time.Duration
}

func newEngine() *engine {
	ctx, cancel := context.WithCancel(context.Background())
	return &engine{
		ctx: ctx, cancel: cancel, finished: make(chan struct{}),
		stops: make(chan stopRequest), completed: make(chan string), wake: make(chan struct{}, 1),
		controls: make(chan controlRequest),
		active:   map[string]*runningTask{}, approvals: map[string]*approval{}, undelivered: map[string]string{},
		runTurn: runtime.Run, enqueue: runtime.Enqueue,
		approvalTimeout: 10 * time.Minute,
	}
}

func recoverTasks() error {
	_, err := store.WriteExec(`UPDATE delegate_tasks SET status='failed',error='服务重启，任务中断',finished_at=CURRENT_TIMESTAMP WHERE status IN ('queued','running')`)
	return err
}

func (e *engine) loop(start <-chan struct{}) {
	defer close(e.finished)
	defer e.workers.Wait()
	defer e.cancel()
	select {
	case <-start:
	case <-e.ctx.Done():
		return
	}
	ticker := time.NewTicker(time.Second) // notices archived leads
	defer ticker.Stop()
	for {
		if e.ctx.Err() != nil || runtime.ShuttingDown() {
			return
		}
		e.schedule()
		e.deliverReady()
		select {
		case <-e.ctx.Done():
			return
		case id := <-e.completed:
			delete(e.active, id)
		case req := <-e.stops:
			req.done <- e.stopTask(req.id)
		case req := <-e.controls:
			req.done <- e.control(req.lead, req.pause)
		case <-e.wake:
		case <-ticker.C:
		}
	}
}
