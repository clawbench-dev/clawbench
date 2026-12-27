package localports

import (
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 这些用例把三个平台的解析路径都跑到：测试机只跑得了一种 OS，而解析代码是
// 纯函数，给它一份假输入就能验证，不必真的在 macOS / Windows 上跑。

type fakeFile struct {
	name string
	dir  bool
}

func (f fakeFile) Name() string               { return f.name }
func (f fakeFile) Size() int64                { return 0 }
func (f fakeFile) Mode() fs.FileMode          { return 0 }
func (f fakeFile) ModTime() time.Time         { return time.Time{} }
func (f fakeFile) IsDir() bool                { return f.dir }
func (f fakeFile) Sys() any                   { return nil }
func (f fakeFile) Info() (fs.FileInfo, error) { return f, nil }
func (f fakeFile) Type() fs.FileMode          { return 0 }

// withPrimitives swaps the OS primitives for fakes and restores them on cleanup.
func withPrimitives(t *testing.T, files map[string]string, dirs map[string][]string, links map[string]string, cmd func(string, ...string) ([]byte, error)) {
	t.Helper()
	prevRead, prevDir, prevLink, prevCmd := readFile, readDir, readlink, runCommand
	readFile = func(name string) ([]byte, error) {
		if v, ok := files[name]; ok {
			return []byte(v), nil
		}
		return nil, errors.New("no such file")
	}
	readDir = func(name string) ([]os.DirEntry, error) {
		names, ok := dirs[name]
		if !ok {
			return nil, errors.New("no such dir")
		}
		out := make([]os.DirEntry, 0, len(names))
		for _, n := range names {
			out = append(out, fs.DirEntry(fakeFile{name: n, dir: true}))
		}
		return out, nil
	}
	readlink = func(name string) (string, error) {
		if v, ok := links[name]; ok {
			return v, nil
		}
		return "", errors.New("no such link")
	}
	if cmd != nil {
		runCommand = cmd
	}
	t.Cleanup(func() { readFile, readDir, readlink, runCommand = prevRead, prevDir, prevLink, prevCmd })
}

// TestDetectPlatformSourceFor pins the OS dispatch: each supported OS reaches
// its own reader (proved by the fake command returning one recognizable row),
// and an unsupported OS returns nil instead of guessing.
func TestDetectPlatformSourceFor(t *testing.T) {
	t.Run("darwin parses lsof", func(t *testing.T) {
		withPrimitives(t, nil, nil, nil, func(name string, args ...string) ([]byte, error) {
			assert.Equal(t, "lsof", name)
			return []byte("node 12345 me 23u IPv4 0x0 TCP *:5173 (LISTEN)\n"), nil
		})
		got := detectPlatformSourceFor("darwin")
		require.Len(t, got, 1)
		assert.Equal(t, 5173, got[0].Port)
		assert.Equal(t, "node", got[0].ProcessName)
	})
	t.Run("windows parses netstat + tasklist", func(t *testing.T) {
		withPrimitives(t, nil, nil, nil, func(name string, args ...string) ([]byte, error) {
			switch name {
			case "netstat":
				return []byte("  TCP    0.0.0.0:8080    0.0.0.0:0    LISTENING    4321\n"), nil
			case "tasklist":
				return []byte("\"nginx.exe\",\"4321\",\"Console\",\"1\",\"12,345 K\"\n"), nil
			}
			return nil, errors.New("unexpected command " + name)
		})
		got := detectPlatformSourceFor("windows")
		require.Len(t, got, 1)
		assert.Equal(t, 8080, got[0].Port)
		assert.Equal(t, "nginx.exe", got[0].ProcessName)
	})
	t.Run("unsupported OS returns nil", func(t *testing.T) {
		assert.Nil(t, detectPlatformSourceFor("plan9"))
	})
}

// TestParseProcNetTCP_ResolvesProcess: the Linux reader maps a LISTEN socket's
// inode to its owning process (name from cmdline[0]'s base, args joined and
// truncated), and a socket with no owning process still comes back with the
// port (only the process fields are empty).
func TestParseProcNetTCP_ResolvesProcess(t *testing.T) {
	procNet := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 12345 1 0000000000000000 100 0 0 10 0
   1: 0100007F:1394 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 67890 1 0000000000000000 20 0 0 10 -1
`
	files := map[string]string{
		"/proc/net/tcp":         procNet,
		"/proc/4242/cmdline":    "/usr/bin/node\x00server.js\x00--port\x008080\x00",
		"/proc/notapid/cmdline": "ignored",
		"/proc/77/cmdline":      "/bin/true\x00",
	}
	dirs := map[string][]string{
		"/proc":         {"4242", "77", "self", "notapid"},
		"/proc/4242/fd": {"0", "3"},
		"/proc/77/fd":   {"1"},
	}
	links := map[string]string{
		"/proc/4242/fd/0": "/dev/null",
		"/proc/4242/fd/3": "socket:[12345]",
		"/proc/77/fd/1":   "socket:[99999]",
	}
	withPrimitives(t, files, dirs, links, nil)

	got := parseProcNetTCP()
	require.Len(t, got, 2)
	byPort := map[int]detectedPortInfo{}
	for _, p := range got {
		byPort[p.Port] = p
	}
	// 0x1F90 = 8080, owned by node; 0x1394 = 5012, inode 67890 has no owner.
	assert.Equal(t, "node", byPort[8080].ProcessName)
	assert.Equal(t, "server.js --port 8080", byPort[8080].ProcessArgs)
	assert.Equal(t, "", byPort[5012].ProcessName, "a socket with no owning process still reports its port")
}

// TestParseProcNetTCP_UnreadableProc: an unreadable /proc/net/tcp is "nothing
// found", not a crash.
func TestParseProcNetTCP_UnreadableProc(t *testing.T) {
	withPrimitives(t, nil, nil, nil, nil)
	assert.Nil(t, parseProcNetTCP())
}

// TestResolveInodeToProcess_TruncatesArgs: long command lines are cut to 120
// runes plus an ellipsis, and the first owner of an inode wins.
func TestResolveInodeToProcess_TruncatesArgs(t *testing.T) {
	long := make([]byte, 0, 300)
	long = append(long, "/bin/long\x00"...)
	for i := 0; i < 60; i++ {
		long = append(long, 'a', 'b', 'c', 'd', 'e', 0)
	}
	files := map[string]string{
		"/proc/100/cmdline": string(long),
		"/proc/200/cmdline": "/bin/second\x00x\x00",
	}
	dirs := map[string][]string{
		"/proc":        {"100", "200"},
		"/proc/100/fd": {"1"},
		"/proc/200/fd": {"1"},
	}
	links := map[string]string{
		"/proc/100/fd/1": "socket:[555]",
		"/proc/200/fd/1": "socket:[555]",
		"/proc/100/fd/2": "pipe:[1]", // non-socket link is skipped
	}
	withPrimitives(t, files, dirs, links, nil)

	got := resolveInodeToProcess()
	info, ok := got[555]
	require.True(t, ok)
	assert.Equal(t, "long", info.Name)
	assert.True(t, len(info.Args) > 100, "args should be joined")
	assert.Equal(t, "…", string(info.Args[len(info.Args)-3:]), "long args end with an ellipsis")
}

// TestParseLsofOutput: header/garbage lines are skipped, the first process for
// a port wins, and a line with no port is ignored.
func TestParseLsofOutput(t *testing.T) {
	out := `COMMAND   PID USER FD TYPE DEVICE SIZE/OFF NODE NAME
node    12345 me   23u IPv4 0x0      0t0  TCP *:5173 (LISTEN)
node    12346 me   24u IPv4 0x0      0t0  TCP 127.0.0.1:5173 (LISTEN)
python  222   me   25u IPv4 0x0      0t0  TCP *:8000 (LISTEN)
weird
`
	got := parseLsofOutput(out)
	byPort := map[int]string{}
	for _, p := range got {
		byPort[p.Port] = p.ProcessName
	}
	assert.Equal(t, "node", byPort[5173], "first process for a port wins")
	assert.Equal(t, "python", byPort[8000])
	assert.Len(t, byPort, 2)
}

// TestParseNetstatOutput: only LISTENING lines count, malformed rows are
// skipped, and the PID is resolved through the injected lookup.
func TestParseNetstatOutput(t *testing.T) {
	out := `Active Connections

  Proto  Local Address          Foreign Address        State           PID
  TCP    0.0.0.0:8080           0.0.0.0:0              LISTENING       4321
  TCP    127.0.0.1:8080         0.0.0.0:0              LISTENING       9999
  TCP    127.0.0.1:5000         127.0.0.1:6000         ESTABLISHED     4321
  TCP    [::]:8443              [::]:0                 LISTENING       555
  TCP    bad-line              LISTENING              1
  TCP    0.0.0.0:7000           0.0.0.0:0              LISTENING       notapid
`
	got := parseNetstatOutput(out, func(portPID map[int]int) map[int]string {
		assert.Equal(t, map[int]int{8080: 4321, 8443: 555}, portPID,
			"first LISTENING row per port wins and non-LISTENING rows are ignored")
		return map[int]string{4321: "nginx.exe", 555: "svc.exe"}
	})
	byPort := map[int]string{}
	for _, p := range got {
		byPort[p.Port] = p.ProcessName
	}
	assert.Equal(t, "nginx.exe", byPort[8080])
	assert.Equal(t, "svc.exe", byPort[8443])
	assert.Len(t, byPort, 2)
}

// TestParseTasklistCSV: only the requested PIDs are kept, quoted CSV fields
// are unquoted, and a non-numeric PID row is skipped.
func TestParseTasklistCSV(t *testing.T) {
	out := `"nginx.exe","4321","Console","1","12,345 K"
"node.exe","777","Console","1","50,000 K"
"junk.exe","notapid","Console","1","1 K"
garbage
`
	got := parseTasklistCSV(out, map[int]bool{4321: true, 888: true})
	assert.Equal(t, map[int]string{4321: "nginx.exe"}, got)
}

// TestResolveWindowsPIDs_EmptyInput: no ports means no tasklist call at all.
func TestResolveWindowsPIDs_EmptyInput(t *testing.T) {
	called := false
	withPrimitives(t, nil, nil, nil, func(string, ...string) ([]byte, error) {
		called = true
		return nil, nil
	})
	got := resolveWindowsPIDs(map[int]int{})
	assert.Empty(t, got)
	assert.False(t, called, "an empty port map must not spawn tasklist")
}

// TestResolveWindowsPIDs_CommandFails: a failing tasklist is an empty map, not
// a crash.
func TestResolveWindowsPIDs_CommandFails(t *testing.T) {
	withPrimitives(t, nil, nil, nil, func(string, ...string) ([]byte, error) {
		return nil, errors.New("tasklist not found")
	})
	assert.Empty(t, resolveWindowsPIDs(map[int]int{8080: 4321}))
}

// TestParseNetstat_CommandFails and TestParseLsof_CommandFails: a missing
// tool is "nothing found".
func TestParseNetstat_CommandFails(t *testing.T) {
	withPrimitives(t, nil, nil, nil, func(string, ...string) ([]byte, error) {
		return nil, errors.New("netstat not found")
	})
	assert.Nil(t, parseNetstat())
}

func TestParseLsof_CommandFails(t *testing.T) {
	withPrimitives(t, nil, nil, nil, func(string, ...string) ([]byte, error) {
		return nil, errors.New("lsof not found")
	})
	assert.Nil(t, parseLsof())
}
