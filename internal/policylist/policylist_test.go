package policylist

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPruneKeepsExistingNamesInOrder(t *testing.T) {
	existing := map[string]bool{"a": true, "c": true}
	got := Prune([]string{"a", "b", "c"}, func(n string) bool { return existing[n] })
	assert.Equal(t, []string{"a", "c"}, got, "顺序必须保持——名单的稳定序是测试与哈希的依赖")
}

func TestPruneEmptyInput(t *testing.T) {
	assert.Empty(t, Prune(nil, func(string) bool { return false }))
	assert.Empty(t, Prune([]string{}, func(string) bool { return false }))
}

func TestPruneAllMissing(t *testing.T) {
	got := Prune([]string{"x", "y"}, func(string) bool { return false })
	assert.Empty(t, got)
}

func TestPruneAllPresent(t *testing.T) {
	got := Prune([]string{"x", "y"}, func(string) bool { return true })
	assert.Equal(t, []string{"x", "y"}, got)
}

// 判据是「存在」而不是「能勾的候选」：exists 返回 false 的必须被清掉，返回
// true 的无论它在不在候选列表里都要留着。这一条钉住的是调用方的责任边界，
// 这里只验证函数本身严格按 exists 的结果走、不做额外猜测。
func TestPruneTrustsExistsExactly(t *testing.T) {
	got := Prune([]string{"a", "b"}, func(n string) bool { return n == "b" })
	assert.Equal(t, []string{"b"}, got)
}

func TestPruneIDsKeepsExistingInOrder(t *testing.T) {
	existing := map[int64]bool{3: true, 1: true}
	got := PruneIDs([]int64{1, 2, 3}, func(id int64) bool { return existing[id] })
	assert.Equal(t, []int64{1, 3}, got)
}

func TestPruneIDsEmptyInput(t *testing.T) {
	assert.Empty(t, PruneIDs(nil, func(int64) bool { return false }))
	assert.Empty(t, PruneIDs([]int64{}, func(int64) bool { return false }))
}

func TestPruneIDsAllMissing(t *testing.T) {
	assert.Empty(t, PruneIDs([]int64{1, 2}, func(int64) bool { return false }))
}
