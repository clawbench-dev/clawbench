package handler

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testdataDir resolves the absolute path of this package's testdata directory
// so tests do not depend on the process working directory.
func testdataDir() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("runtime.Caller failed")
	}
	return filepath.Join(filepath.Dir(file), "testdata")
}

// stubSupervisorProbe points IsRunningUnderSupervisor' cgroup file and
// systemctl stub at test-controlled fixtures, and returns a restore func.
func stubSupervisorProbe(cgroupFixture string, mainPID func(unit string) string) func() {
	systemdCgroupPath = cgroupFixture
	systemctlShowFunc = mainPID
	return func() {
		systemdCgroupPath = "/proc/self/cgroup"
		systemctlShowFunc = systemctlShowMainPID
	}
}

func clearSupervisorEnv(t *testing.T) {
	t.Helper()
	t.Setenv("container", "")
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
}

// ---------- currentSystemdUnit ----------

func TestCurrentSystemdUnit_ExtractsUnitFromCgroupPath(t *testing.T) {
	restore := stubSupervisorProbe(filepath.Join(testdataDir(), "cgroup-tat-agent"), nil) // "0::/system.slice/tat_agent.service"
	defer restore()

	assert.Equal(t, "tat_agent.service", currentSystemdUnit())
}

// Regression test for Windows CI: git checks out fixture files with CRLF line
// endings when no .gitattributes pins them, turning "….service\n" into
// "….service\r\n". currentSystemdUnit must tolerate the trailing \r.
func TestCurrentSystemdUnit_CRLFLineEnding(t *testing.T) {
	cgroupFile := filepath.Join(t.TempDir(), "cgroup")
	require.NoError(t, os.WriteFile(cgroupFile, []byte("0::/system.slice/tat_agent.service\r\n"), 0o644))
	restore := stubSupervisorProbe(cgroupFile, nil)
	defer restore()

	assert.Equal(t, "tat_agent.service", currentSystemdUnit())
}

func TestCurrentSystemdUnit_NonServicePathReturnsEmpty(t *testing.T) {
	restore := stubSupervisorProbe(filepath.Join(testdataDir(), "cgroup-container-only"), nil) // 纯容器路径，无 .service
	defer restore()

	assert.Equal(t, "", currentSystemdUnit())
}

func TestCurrentSystemdUnit_UnreadableFileReturnsEmpty(t *testing.T) {
	restore := stubSupervisorProbe(filepath.Join(testdataDir(), "does-not-exist"), nil)
	defer restore()

	assert.Equal(t, "", currentSystemdUnit())
}

// ---------- unitMainPID ----------

func TestUnitMainPID_ReturnsNumericPID(t *testing.T) {
	restore := stubSupervisorProbe("", func(string) string { return "12345" })
	defer restore()

	assert.Equal(t, "12345", unitMainPID("clawbench.service"))
}

func TestUnitMainPID_ZeroMeansInactiveReturnsEmpty(t *testing.T) {
	restore := stubSupervisorProbe("", func(string) string { return "0" })
	defer restore()

	assert.Equal(t, "", unitMainPID("clawbench.service"))
}

func TestUnitMainPID_SpacesTrimmed(t *testing.T) {
	restore := stubSupervisorProbe("", func(string) string { return "  42  \n" })
	defer restore()

	assert.Equal(t, "42", unitMainPID("clawbench.service"))
}

// ---------- systemctlShowMainPID ----------

// The unit name comes from a cgroup path on disk, so a name that could be
// something other than a systemd unit must never reach exec. These are refused
// before systemctl runs (which also makes the test independent of the host).
func TestSystemctlShowMainPID_RejectsInvalidUnitName(t *testing.T) {
	for _, unit := range []string{
		"",
		"clawbench",
		"clawbench.service --help",
		"../../etc/passwd.service",
		"clawbench.service;rm -rf /",
		"clawbench.socket",
	} {
		t.Run(unit, func(t *testing.T) {
			assert.Equal(t, "", systemctlShowMainPID(unit))
		})
	}
}

func TestSystemctlShowMainPID_AcceptsSystemdUnitName(t *testing.T) {
	assert.True(t, systemdUnitNamePattern.MatchString("clawbench.service"))
	assert.True(t, systemdUnitNamePattern.MatchString("tat_agent.service"))
	assert.True(t, systemdUnitNamePattern.MatchString("user@1000.service"))
}

// ---------- IsRunningUnderSupervisor (systemd MainPID branch) ----------

// 原版把继承自 systemd agent shell 的 INVOCATION_ID 当作"受托管"依据，
// 导致升级走"等 supervisor 拉起"分支而假死。修复后：身处某 unit 的 cgroup
// 但自己不是该 unit MainPID（例如从 tat_agent shell setsid 起的进程），
// 即使带 INVOCATION_ID 也必须判非托管。
func TestIsRunningUnderSupervisor_InAgentShellNotMainPIDIsNotSupervised(t *testing.T) {
	restore := stubSupervisorProbe(filepath.Join(testdataDir(), "cgroup-tat-agent"), func(unit string) string {
		if unit == "tat_agent.service" {
			return "8888" // 一个与当前测试进程不同的 MainPID
		}
		return ""
	})
	defer restore()
	clearSupervisorEnv(t)
	t.Setenv("INVOCATION_ID", "02e058d71812411ba98abd659f5fd10a")

	assert.False(t, IsRunningUnderSupervisor(),
		"in systemd unit cgroup but not the unit's MainPID => not supervised")
}

// 真托管：systemd 服务 ExecStart 的 MainPID 即本进程。
func TestIsRunningUnderSupervisor_IsMainPIDOfUnitIsSupervised(t *testing.T) {
	restore := stubSupervisorProbe(filepath.Join(testdataDir(), "cgroup-clawbench-service"),
		func(string) string { return strconv.Itoa(os.Getpid()) })
	defer restore()
	clearSupervisorEnv(t)
	t.Setenv("INVOCATION_ID", "some-id")

	assert.True(t, IsRunningUnderSupervisor(),
		"self is the unit's MainPID => supervised, upgrade waits for systemd restart")
}

// npm 的启动器（bin/clawbench，node 脚本）作为 unit 的 MainPID，真正的服务
// 二进制是它的子进程。服务退出会让启动器退出、systemd 重启 unit，因此这种
// 部署也是受托管的；否则升级会走自重启助手路径，助手随 unit 重启被 cgroup
// 清理杀掉，二进制永远换不掉。
func TestIsRunningUnderSupervisor_LauncherMainPIDIsSupervised(t *testing.T) {
	// 用 stub 的祖先链表达「MainPID 就是父进程」，与下面几个用例同一口径：
	// 真读 os.Getppid() 再靠 /proc 往上查，在 Windows 上没有 /proc，这条会红。
	self := os.Getpid()
	parent := self + 80001
	stubAncestorChain(t, map[int]int{self: parent, parent: 1})
	restore := stubSupervisorProbe(filepath.Join(testdataDir(), "cgroup-clawbench-service"),
		func(string) string { return strconv.Itoa(parent) })
	defer restore()
	clearSupervisorEnv(t)
	t.Setenv("INVOCATION_ID", "some-id")

	assert.True(t, IsRunningUnderSupervisor(),
		"unit MainPID is our direct parent (a launcher) => supervised")
}

// 真实进程树的构造「MainPID 是祖先但不是父也不是祖父」：用 stub 的
// parentPIDOf 链表达稳定、可移植的拓扑（不依赖 /proc 或宿主实际进程树）。
func stubAncestorChain(t *testing.T, chain map[int]int) {
	t.Helper()
	orig := parentPIDOf
	parentPIDOf = func(pid int) int { return chain[pid] }
	t.Cleanup(func() { parentPIDOf = orig })
}

// 受托管：MainPID 是祖父（systemd → node (MainPID) → sh → binary）。
func TestIsRunningUnderSupervisor_GrandparentLauncherIsSupervised(t *testing.T) {
	self := os.Getpid()
	grandparent := self + 50000
	parent := self + 50001
	stubAncestorChain(t, map[int]int{self: parent, parent: grandparent, grandparent: 1})
	restore := stubSupervisorProbe(filepath.Join(testdataDir(), "cgroup-clawbench-service"),
		func(string) string { return strconv.Itoa(grandparent) })
	defer restore()
	clearSupervisorEnv(t)
	t.Setenv("INVOCATION_ID", "some-id")

	assert.True(t, IsRunningUnderSupervisor(),
		"MainPID is the grandparent launcher (launcher -> sh -> binary) => supervised")
}

// 非托管：MainPID 是曾祖父（超过 2 跳上限），systemd 重启的是那个进程而不是
// 本进程，不能判受托管。沿链往上找必须有上限，否则 PID 1 之类的远祖会误判。
func TestIsRunningUnderSupervisor_AncestorBeyondTwoHopsIsNotSupervised(t *testing.T) {
	self := os.Getpid()
	gp := self + 60002
	p := self + 60001
	great := self + 60003
	stubAncestorChain(t, map[int]int{self: p, p: gp, gp: great, great: 1})
	restore := stubSupervisorProbe(filepath.Join(testdataDir(), "cgroup-clawbench-service"),
		func(string) string { return strconv.Itoa(great) })
	defer restore()
	clearSupervisorEnv(t)
	t.Setenv("INVOCATION_ID", "some-id")

	assert.False(t, IsRunningUnderSupervisor(),
		"MainPID beyond the two-hop launcher chain => not supervised")
}

// 手工用 setsid/nohup 从 systemd shell 起的进程：同 cgroup、带
// INVOCATION_ID，但 MainPID 是 PID 1（或无关进程），必须判非托管。
func TestIsRunningUnderSupervisor_UnrelatedMainPIDIsNotSupervised(t *testing.T) {
	self := os.Getpid()
	p := self + 70001
	// Three links above self (self -> p -> gp -> 1) so that the two-hop
	// launcher window does not reach PID 1: an unrelated MainPID must be
	// rejected regardless of what it is.
	gp := self + 70002
	stubAncestorChain(t, map[int]int{self: p, p: gp, gp: 1})
	restore := stubSupervisorProbe(filepath.Join(testdataDir(), "cgroup-clawbench-service"),
		func(string) string { return "1" })
	defer restore()
	clearSupervisorEnv(t)
	t.Setenv("INVOCATION_ID", "some-id")

	assert.False(t, IsRunningUnderSupervisor(),
		"MainPID 1 is not within the launcher chain => not supervised")
}

// systemctl 不可用/unit inactive（MainPID 为空或 0）时，即使 cgroup 指向某 unit
// 也判非托管 —— 失败方向安全，走哨兵自启。
func TestIsRunningUnderSupervisor_UnitMainPIDUnknownIsNotSupervised(t *testing.T) {
	restore := stubSupervisorProbe(filepath.Join(testdataDir(), "cgroup-tat-agent"), func(string) string { return "" })
	defer restore()
	clearSupervisorEnv(t)
	t.Setenv("INVOCATION_ID", "some-id")

	assert.False(t, IsRunningUnderSupervisor(),
		"cannot confirm MainPID => treat as not supervised (fail-safe)")
}

// ---------- 容器/无 cgroup 分支（回归保护） ----------

func TestIsRunningUnderSupervisor_ContainerEnvStillSupervised(t *testing.T) {
	restore := stubSupervisorProbe(filepath.Join(testdataDir(), "cgroup-container-only"), func(string) string { return "" })
	defer restore()
	clearSupervisorEnv(t)
	t.Setenv("INVOCATION_ID", "")
	t.Setenv("container", "docker")

	assert.True(t, IsRunningUnderSupervisor(), "container env => supervised")
}

func TestIsRunningUnderSupervisor_NoIndicatorsNoUnitReturnsFalse(t *testing.T) {
	restore := stubSupervisorProbe(filepath.Join(testdataDir(), "cgroup-empty"), func(string) string { return "" })
	defer restore()
	clearSupervisorEnv(t)
	t.Setenv("INVOCATION_ID", "")

	assert.False(t, IsRunningUnderSupervisor(), "no indicators and no unit => not supervised")
}
