package todo

import (
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"clawbench/internal/i18n"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// DueNotice 是一条到期提醒的内容。
//
// 写通知的能力由 main（组合根）注入，而不是本包 import internal/service：
// internal/archguard 的「service 只放会话运行时」规则不允许新包引 service。
// main 把它接到 service.StoreNotification（kind=app、event_type=todo_due），
// 广播、IM 推送、通知中心全是现成的那一套。
type DueNotice struct {
	EventID   string
	EventType string
	Title     string
	Body      string
	ProjectID int64
	SubjectID string
}

// storeNoticeMu 保护 storeNotice：main 在启动时注入，worker goroutine 并发读；
// 热更新或测试里也可能重新注入。
var (
	storeNoticeMu sync.RWMutex
	storeNotice   func(DueNotice) bool
)

// SetNotifier 由 main 注入通知写入函数（在 startPlugins 之前调用）。未注入时
// worker 只查不发（测试里可以自己注入一个记录器）。
func SetNotifier(fn func(DueNotice) bool) {
	storeNoticeMu.Lock()
	storeNotice = fn
	storeNoticeMu.Unlock()
}

func notifier() func(DueNotice) bool {
	storeNoticeMu.RLock()
	defer storeNoticeMu.RUnlock()
	return storeNotice
}

// 到期提醒 worker。
//
// 不新造通知机制：只往已有的 notifications 表写一条（kind=app、
// event_type=todo_due），StoreNotification 里已有的 broadcastAppNotification
// 会做剩下的（pending_events + WS 广播 + IM 推送）。前端已有的
// app_notification 分支弹完成卡片、失焦时出浏览器通知。
//
// 去重靠 notifications.event_id 的 UNIQUE：todo_due:<id>:<due_date>，一条待办
// 的一个截止日期只提醒一次；改了截止日期就是新 event_id，会重新提醒。

const reminderInterval = 60 * time.Second

var (
	reminderMu     sync.Mutex
	reminderStopCh chan struct{}
	reminderDoneCh chan struct{}
)

// startReminderWorker 起到期提醒 goroutine。幂等：已在跑就不重复起。
func startReminderWorker() {
	reminderMu.Lock()
	defer reminderMu.Unlock()
	if reminderStopCh != nil {
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	reminderStopCh = stop
	reminderDoneCh = done
	go func() {
		defer close(done)
		// 启动后立刻先查一次：服务停着的那天错过的到期，开机补提醒一次。
		checkDueTodos()
		t := time.NewTicker(reminderInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				checkDueTodos()
				// 已完成待办的自动清理：节流在函数内部（最多 6 小时一次），
				// 每轮重读配置，改开关立即生效。
				_, _ = MaybeCleanupDoneTodos()
			}
		}
	}()
}

// stopReminderWorker 停掉 worker 并等它退出。幂等。
func stopReminderWorker() {
	reminderMu.Lock()
	stop, done := reminderStopCh, reminderDoneCh
	reminderStopCh, reminderDoneCh = nil, nil
	reminderMu.Unlock()
	if stop == nil {
		return
	}
	close(stop)
	<-done
}

// checkDueTodos 扫一遍「未完成且截止日期 <= 今天」的待办，逐条写通知。
// today 可注入（测试用）；生产传 "" 表示服务器本地今天。
func checkDueTodos() {
	checkDueTodosOn(time.Now())
}

// 开关由插件生命周期负责：todo.enabled 关掉时 syncPluginLifecycle 会调 Stop
// 停掉 goroutine（Start 也只在开着时被调）。这里不再自己读配置——那是并发
// 读 model.ConfigInstance 与热更新写它之间的数据竞争。
func checkDueTodosOn(now time.Time) {
	if !store.ReadDBReady() {
		return
	}
	today := now.Format("2006-01-02")
	rows, err := store.ReadDB().Query(
		`SELECT id, project_id, title, detail, due_date FROM todos
		 WHERE status = 'open' AND due_date != '' AND due_date <= ?
		 ORDER BY id`, today)
	if err != nil {
		slog.Warn("todo reminder: query due todos failed", "error", err)
		return
	}
	defer func() { _ = rows.Close() }()
	type due struct {
		id        int64
		projectID int64
		title     string
		detail    string
		dueDate   string
	}
	var list []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.projectID, &d.title, &d.detail, &d.dueDate); err != nil {
			slog.Warn("todo reminder: scan failed", "error", err)
			continue
		}
		list = append(list, d)
	}
	if err := rows.Err(); err != nil {
		slog.Warn("todo reminder: iterate due todos failed", "error", err)
		return
	}
	notify := notifier()
	if notify == nil {
		return
	}
	for _, d := range list {
		// event_id 的 UNIQUE 就是去重：同一截止日期写第二次会被忽略（返回 false）。
		notify(DueNotice{
			EventID:   fmt.Sprintf("todo_due:%d:%s", d.id, d.dueDate),
			EventType: "todo_due",
			Title:     i18n.T(i18n.LocalizerForLocale(model.Language), "TodoDueNoticeTitle", map[string]any{"Title": d.title}),
			Body:      d.detail,
			ProjectID: d.projectID,
			SubjectID: strconv.FormatInt(d.id, 10),
		})
	}
}
