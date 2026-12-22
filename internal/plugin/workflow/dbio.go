package workflow

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"

	"clawbench/internal/store"
)

// dbio.go 是本包的数据库访问接缝。
//
// 生产走 store 的全局连接（WriteExec 全进程一把写锁 / ReadDB 只读池）；
// 测试可以换成自己的 *sql.DB（见 store_test.go 的 setupWorkflowDB），这样
// 引擎与 store 的用例不必依赖生产库就位、也不必起任何 AI 后端。
//
// 这层薄接缝不是「为未来设计」：workflow 的表只在生产 schema 里，测试用
// 内存库时 reader 与 writer 必须同时指向同一个连接（:memory: 每个连接一份
// 库），而 store 只允许被全局替换一次——于是本包自己持有引用，测试直接换。

type dbReader interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

type dbWriter interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// dbHooks 是当前的读写实现，生产为 store 的全局连接。
var dbHooks = struct {
	read  func() dbReader
	write func() dbWriter
}{}

func init() {
	dbHooks.read = func() dbReader {
		// store 的读池是 *sql.DB 包成的接口：没初始化时返回的是「非 nil 接口 +
		// nil 指针」，直接调会 panic。没就绪就返回 nil，让 dbReady 能判断。
		if !store.ReadDBReady() {
			return nil
		}
		return store.ReadDB()
	}
	dbHooks.write = func() dbWriter { return storeWriteAdapter{} }
}

// storeWriteAdapter 让 store.WriteExec 满足 dbWriter。
type storeWriteAdapter struct{}

func (storeWriteAdapter) Exec(query string, args ...any) (sql.Result, error) {
	return store.WriteExec(query, args...)
}

func readDB() dbReader { return dbHooks.read() }

// dbReady 报告数据库访问是否已经就绪。单测里 handler 可能没装库（store 未初始化），
// 这时读库会拿到 nil 接口，调用方据此跳过而不是 panic。
func dbReady() bool { return readDB() != nil }

func writeExec(q string, args ...any) (sql.Result, error) {
	return dbHooks.write().Exec(q, args...)
}

// marshalGraph 把图序列化成入库的 JSON。
func marshalGraph(g Graph) (string, error) {
	if g.Version == 0 {
		g.Version = GraphVersion
	}
	b, err := json.Marshal(g)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// marshalState 把账本序列化。空账本写 '{}' 而不是 'null'（列默认值是 '{}'）。
func marshalState(s *RunState) (string, error) {
	if s == nil {
		return "{}", nil
	}
	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// unmarshalState 读账本，空串/null 返回空账本。缺省字段补零值。
func unmarshalState(raw string) (RunState, error) {
	var s RunState
	if raw == "" || raw == "null" {
		s.ensure()
		return s, nil
	}
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return RunState{}, err
	}
	s.ensure()
	return s, nil
}

// randomHex 返回 n 字节的随机十六进制串（12 字节 = 24 字符）。
func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand 失败意味着系统熵源不可用；返回空串让调用方拿到明显
		// 错误的 id（与 service 生成会话 id 的策略一致）。
		return ""
	}
	return hex.EncodeToString(b)
}
