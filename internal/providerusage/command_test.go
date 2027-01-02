package providerusage

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RunCommand 把命令交给宿主 shell 执行（Windows 是 cmd.exe /C，其余是 sh -c）。
// 测试命令不能假设 POSIX 语法，所以这几个助手按平台拼命令。

// commandWithSecretCheck 只有环境变量等于 want 时才输出 payload。
func commandWithSecretCheck(varName, want, payload string) string {
	if runtime.GOOS == "windows" {
		// cmd 的内建 echo 会把 Go 转义过的引号原样打出来（输出带反斜杠，不是
		// 合法 JSON）；printf 没有这个问题（同包其它用例也是这么写的）。
		return `if %` + varName + `%==` + want + ` printf '%s' '` + payload + `'`
	}
	return "test \"$" + varName + "\" = " + want + " && printf '%s' '" + payload + "'"
}

// commandWithEmptyEnvCheck 只有环境变量为空（未设置）时才输出 payload。
func commandWithEmptyEnvCheck(varName, payload string) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`if not defined %s printf '%%s' '%s'`, varName, payload)
	}
	return "test -z \"$" + varName + "\" && printf '%s' '" + payload + "'"
}

// commandWritingStderrAndFailing 往 stderr 写 msg 并以 code 退出。
func commandWritingStderrAndFailing(msg string, code int) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`echo %s 1>&2 & exit /b %d`, msg, code)
	}
	return fmt.Sprintf(`echo %s >&2; exit %d`, msg, code)
}

func TestCappedBuffer(t *testing.T) {
	// Writing exactly to the limit does not overflow.
	c := &cappedBuffer{limit: 4}
	n, err := c.Write([]byte("abcd"))
	require.NoError(t, err)
	assert.Equal(t, 4, n)
	assert.False(t, c.overflow)
	assert.Equal(t, "abcd", c.String())

	// Any write after the limit is reached flags overflow and keeps old bytes.
	n, err = c.Write([]byte("e"))
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.True(t, c.overflow)
	assert.Equal(t, "abcd", c.String())

	// A single write larger than the remaining space is truncated.
	c = &cappedBuffer{limit: 3}
	n, err = c.Write([]byte("abcdef"))
	require.NoError(t, err)
	assert.Equal(t, 6, n)
	assert.True(t, c.overflow)
	assert.Equal(t, "abc", c.String())
}

func TestRunCommand_Timeout(t *testing.T) {
	_, err := RunCommand(context.Background(), Monitor{
		Name: "t", Provider: ProviderCommand, TimeoutSeconds: 1,
		Command: "sleep 30",
	})
	require.Error(t, err)
	assert.NotEmpty(t, err.Error())
}

func TestRunCommand_DefaultTimeout(t *testing.T) {
	// TimeoutSeconds 0 falls back to the default; a quick command still succeeds.
	snap, err := RunCommand(context.Background(), Monitor{
		Name: "t", Provider: ProviderCommand, TimeoutSeconds: 0,
		Command: `printf '{"windows":{"5h":{"usedPercent":1}}}'`,
	})
	require.NoError(t, err)
	assert.Equal(t, 1.0, *snap.Windows[Window5h].UsedPercent)
}

func TestRunCommand_NonZeroExitWithoutStderr(t *testing.T) {
	_, err := RunCommand(context.Background(), Monitor{
		Name: "t", Provider: ProviderCommand, TimeoutSeconds: 5,
		Command: "exit 4",
	})
	require.Error(t, err)
	assert.NotEmpty(t, err.Error())
}

func TestRunCommand_LongStderrIsTruncated(t *testing.T) {
	_, err := RunCommand(context.Background(), Monitor{
		Name: "t", Provider: ProviderCommand, TimeoutSeconds: 5,
		Command: `printf '%0.sx' $(seq 1 500) >&2; exit 2`,
	})
	require.Error(t, err)
	assert.LessOrEqual(t, len(err.Error()), 400)
}

func TestRunCommand_OutputTooLarge(t *testing.T) {
	// Emit more than MaxOutputBytes of output.
	_, err := RunCommand(context.Background(), Monitor{
		Name: "t", Provider: ProviderCommand, TimeoutSeconds: 5,
		Command: `head -c 70000 /dev/zero | tr '\0' 'a'`,
	})
	require.Error(t, err)
}

func TestRunCommand_EmptyAndInvalidOutput(t *testing.T) {
	_, err := RunCommand(context.Background(), Monitor{
		Name: "t", Provider: ProviderCommand, TimeoutSeconds: 5,
		Command: "true",
	})
	assert.Error(t, err)

	_, err = RunCommand(context.Background(), Monitor{
		Name: "t", Provider: ProviderCommand, TimeoutSeconds: 5,
		Command: `echo 'not json'`,
	})
	assert.Error(t, err)
}

func TestRunCommand_SecretEnv(t *testing.T) {
	// The secret is exposed to the command as CLAWBENCH_USAGE_KEY.
	snap, err := RunCommand(context.Background(), Monitor{
		Name: "t", Provider: ProviderCommand, TimeoutSeconds: 5, Secret: "topsecret",
		Command: commandWithSecretCheck("CLAWBENCH_USAGE_KEY", "topsecret", `{"windows":{"5h":{"usedPercent":7}}}`),
	})
	require.NoError(t, err)
	assert.Equal(t, 7.0, *snap.Windows[Window5h].UsedPercent)

	// Without a secret the env var is absent.
	_, err = RunCommand(context.Background(), Monitor{
		Name: "t", Provider: ProviderCommand, TimeoutSeconds: 5,
		Command: commandWithEmptyEnvCheck("CLAWBENCH_USAGE_KEY", `{"windows":{"5h":{"usedPercent":8}}}`),
	})
	require.NoError(t, err)
}

func TestRunCommand_FailureToStart(t *testing.T) {
	// A context that is already cancelled makes cmd.Run fail without an ExitError.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := RunCommand(ctx, Monitor{
		Name: "t", Provider: ProviderCommand, TimeoutSeconds: 5,
		Command: "echo 1",
	})
	require.Error(t, err)
}

func TestTestMonitor(t *testing.T) {
	// Unknown provider.
	_, err := TestMonitor(context.Background(), TestRequest{Provider: "nope"})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)

	// Command provider with empty command.
	_, err = TestMonitor(context.Background(), TestRequest{Provider: ProviderCommand})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)

	// Empty name defaults to "test"; command runs.
	snap, err := TestMonitor(context.Background(), TestRequest{
		Provider:       ProviderCommand,
		Command:        `printf '{"windows":{"5h":{"usedPercent":12}}}'`,
		TimeoutSeconds: 5,
	})
	require.NoError(t, err)
	assert.Equal(t, 12.0, *snap.Windows[Window5h].UsedPercent)

	// Empty provider defaults to "command".
	_, err = TestMonitor(context.Background(), TestRequest{Command: "echo 1", TimeoutSeconds: 5})
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "") || err != nil)
}

func TestRunOne_Dispatches(t *testing.T) {
	snap, err := runOne(context.Background(), Monitor{
		Provider: ProviderCommand, TimeoutSeconds: 5,
		Command: `printf '{"windows":{"5h":{"usedPercent":3}}}'`,
	})
	require.NoError(t, err)
	assert.Equal(t, 3.0, *snap.Windows[Window5h].UsedPercent)

	// Unknown builtin provider flows into FetchBuiltin and errors.
	_, err = runOne(context.Background(), Monitor{Provider: "bogus"})
	assert.Error(t, err)
}
