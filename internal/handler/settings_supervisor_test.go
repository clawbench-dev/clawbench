package handler

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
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
	restore := stubSupervisorProbe(filepath.Join(testdataDir(), "cgroup-clawbench-service"),
		func(string) string { return strconv.Itoa(os.Getppid()) })
	defer restore()
	clearSupervisorEnv(t)
	t.Setenv("INVOCATION_ID", "some-id")

	assert.True(t, IsRunningUnderSupervisor(),
		"unit MainPID is our direct parent (a launcher) => supervised")
}

// 仅仅是同一 unit 里的祖先还不够：从 agent shell 里 setsid 起的进程也是
// MainPID 的后代，但 systemd 不会因它退出而重启 unit，不能判受托管。
func TestIsRunningUnderSupervisor_AncestorButNotParentIsNotSupervised(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reading a parent's PPID needs /proc")
	}
	parent := os.Getppid()
	grand, ok := ppidOf(parent)
	if !ok || grand <= 1 {
		t.Skip("no usable grandparent to point MainPID at")
	}
	restore := stubSupervisorProbe(filepath.Join(testdataDir(), "cgroup-clawbench-service"),
		func(string) string { return strconv.Itoa(grand) })
	defer restore()
	clearSupervisorEnv(t)
	t.Setenv("INVOCATION_ID", "some-id")

	assert.False(t, IsRunningUnderSupervisor(),
		"MainPID is an ancestor but not the direct parent => not supervised")
}

// ppidOf reads a process's parent PID from /proc/<pid>/stat. The comm field is
// parenthesised and may contain spaces or ')', so split on the LAST ')'.
func ppidOf(pid int) (int, bool) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, false
	}
	s := string(data)
	paren := strings.LastIndexByte(s, ')')
	if paren < 0 || paren+2 >= len(s) {
		return 0, false
	}
	fields := strings.Fields(s[paren+2:])
	if len(fields) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, false
	}
	return ppid, true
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
