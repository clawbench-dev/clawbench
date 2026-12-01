//go:build linux

package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"clawbench/internal/model"
	"clawbench/internal/platform"
)

// The few OS calls this command depends on are indirected here so the
// install/uninstall/status flows can be exercised without root, without a real
// systemd and without touching /etc. Same idea as runCommand and
// pinServiceBinary below.
var (
	geteuid                  = os.Geteuid
	executablePath           = os.Executable
	userHomeDir              = os.UserHomeDir
	serviceStdin   io.Reader = os.Stdin
	isContainer              = platform.IsContainer
)

// RunServiceCommand handles the "clawbench service" subcommand.
//
// Everything here is done by running systemctl and writing a unit file — there
// is no cgo and no D-Bus binding. The unit file is the only thing this command
// creates; systemd does the rest.
func RunServiceCommand(args []string) int {
	action := ""
	if len(args) > 0 {
		action = args[0]
	}
	switch action {
	case "install":
		return runServiceInstall(args[1:])
	case "uninstall":
		return runServiceUninstall()
	case "status":
		return runServiceStatus()
	case "", "help", "--help", "-h":
		printServiceUsage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "clawbench service: 未知动作 %q\n\n", action)
		printServiceUsage()
		return 2
	}
}

func printServiceUsage() {
	fmt.Println("用法: clawbench service <install|uninstall|status> [--binary PATH]")
	fmt.Println()
	fmt.Println("  install    把 ClawBench 注册成开机自动运行的服务")
	fmt.Println("  uninstall  卸载该服务（不会删数据目录）")
	fmt.Println("  status     查看服务当前状态")
	fmt.Println()
	fmt.Println("  --binary PATH  指定要注册的 clawbench 二进制路径。一般不需要：")
	fmt.Println("                 默认用 PATH 上那个固定入口（npm -g 装出来的那个），")
	fmt.Println("                 升级后会指向新版本，服务跟着用新版。")
	fmt.Println("                 只在你把程序放到 PATH 之外时才需要指定。")
}

// serviceUnitName is the systemd unit this command manages.
const serviceUnitName = "clawbench.service"

// serviceOutcome is a decision plus the reason shown to the user when the
// decision is "refuse".
type serviceOutcome struct {
	ok     bool
	reason string
	// note is a non-fatal remark printed after a successful install (e.g. the
	// stable entry is a launcher that systemd cannot supervise directly).
	note string
}

// decideServiceInstall reports whether this install can be registered as a
// systemd service, and why not when it cannot.
//
// systemd availability is deliberately NOT decided here: only the caller can
// tell the user/system scopes apart, and it probes both before writing
// anything. This function answers the one question that depends on the paths.
//
// ExecStart must be the REAL server binary. The server decides whether it is
// supervised by checking that it IS the unit's MainPID (settings.go
// IsRunningUnderSupervisor). Pinning the npm launcher (`<prefix>/bin/clawbench`,
// a node script that spawns the platform binary as a CHILD, detached) breaks
// that: systemd's MainPID is node, the server is not, and every path that
// restarts by "exec self / spawn a replacement" launches a second server that
// then fights systemd for the data-directory lock.
//
// The real binary still has to survive an upgrade. npm installs each version
// into its own directory inside node_modules and deletes the old one on
// upgrade, so the path is only safe once it is COPIED out to a fixed location
// (stableCopy). On the next install the copy is refreshed from the new version.
//
//	exePath      real server binary; the npm launcher is resolved away by
//	             resolveRealExecutable
//	isVersioned  exePath lives inside node_modules
//	stableCopy   fixed destination, only considered when isVersioned
func decideServiceInstall(exePath string, isVersioned bool, stableCopy string, isContainer, managed bool) (string, serviceOutcome) {
	if isContainer {
		return "", serviceOutcome{reason: "当前在容器里运行，服务的启停由容器来管（docker --restart / k8s），不需要也不应该再装一层 systemd。"}
	}
	if managed {
		return "", serviceOutcome{reason: "当前进程由 ClawBench 桌面客户端托管，服务只能由客户端启停。"}
	}
	if exePath == "" {
		return "", serviceOutcome{reason: "解析不到当前二进制的路径，无法写服务文件。"}
	}
	if isVersioned {
		if stableCopy == "" {
			return "", serviceOutcome{reason: fmt.Sprintf(
				"读不到 HOME，无法给 npm 装的二进制选一个固定的存放位置：\n  %s", exePath)}
		}
		return stableCopy, serviceOutcome{ok: true, note: fmt.Sprintf(
			"当前是从 npm 装的，二进制在会被升级覆盖的目录里：\n  %s\n已改成一个固定位置，服务从这里启动：\n  %s\n升级后重新执行一次 clawbench service install 即可换成新版本。", exePath, stableCopy)}
	}
	return exePath, serviceOutcome{ok: true}
}

// servicePinnedDir is where an npm-installed binary is copied to before being
// pinned into the unit: $HOME/.clawbench-bin, deliberately OUTSIDE the data
// directory (~/.clawbench) so it is never mistaken for data and never touched
// by `--data-dir` experiments. A fixed path with no version in it.
func servicePinnedDir(home string) string {
	return filepath.Join(home, ".clawbench-bin")
}

func servicePinnedBinary(home string) string {
	return filepath.Join(servicePinnedDir(home), "clawbench")
}

// pinServiceBinary is a seam: replaceable in tests, it lands in an unwritable
// /usr/local/bin when run for real.
var pinServiceBinary = func(src, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	tmp := dest + ".tmp"
	// WriteFile only applies the mode when it CREATES the file; a leftover
	// .tmp from an interrupted run keeps its old bits, so the Chmod is needed.
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil { //nolint:gosec // G302: an executable binary, not a secret
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dest)
}

// buildUnitFile renders the systemd unit for this installation.
//
// Environment=HOME is written explicitly in BOTH scopes. systemd does not guess
// HOME once User= is set for a system service, and a user unit's manager may
// not have it either; the AI CLIs ClawBench spawns read their config from $HOME
// and silently fall back to defaults without it, which looks like "the agent
// forgot its settings" rather than a missing variable.
//
// ExecStart runs the binary directly, never a shell wrapper and never the npm
// launcher: the server decides whether it is supervised by checking that it IS
// the unit's MainPID (internal/handler/settings.go IsRunningUnderSupervisor),
// and a wrapper breaks that check — the restart path would then start a
// sentinel and fight systemd for the data-directory lock.
func buildUnitFile(exe, dataDir, user, home string) string {
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=ClawBench Server\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n")
	// StartLimit* belong to [Unit], not [Service]: systemd silently IGNORES
	// them in [Service] ("Unknown key name ... ignoring"), which would leave the
	// crash-loop guard below unarmed while looking configured.
	// Crash-loop guard for Restart=always: a unit that dies immediately at
	// startup (bad config, missing data dir) would otherwise restart forever
	// and fill the journal; 5 tries in 10 minutes, then "failed" — diagnosable
	// from `systemctl status`.
	b.WriteString("StartLimitIntervalSec=600\n")
	b.WriteString("StartLimitBurst=5\n")
	b.WriteString("\n[Service]\n")
	b.WriteString("Type=simple\n")
	if user != "" {
		fmt.Fprintf(&b, "User=%s\n", user)
	}
	fmt.Fprintf(&b, "Environment=HOME=%s\n", systemdQuote(home))
	fmt.Fprintf(&b, "WorkingDirectory=%s\n", systemdQuote(home))
	fmt.Fprintf(&b, "ExecStart=%s --data-dir %s\n", systemdQuote(exe), systemdQuote(dataDir))
	// SIGTERM is what the server already handles for a graceful shutdown; this
	// only documents it.
	b.WriteString("ExecReload=/bin/kill -TERM $MAINPID\n")
	// always, not on-failure: a self-upgrade ends with the process exiting
	// cleanly after swapping its own binary, and on-failure would leave the
	// freshly installed version sitting there unstarted. The cost is that a
	// `systemctl stop` is also "restarted" — except systemd does not do that:
	// a stop requested by an admin suppresses the restart rule.
	b.WriteString("Restart=always\n")
	b.WriteString("RestartSec=2\n")
	// The server drains live streams before closing the listener; the default
	// 90s kill timeout is generous, but 30s matches what the restart path waits
	// for and keeps a stuck shutdown from hanging a `systemctl restart`.
	b.WriteString("TimeoutStopSec=30\n")
	b.WriteString("\n[Install]\n")
	if user != "" {
		b.WriteString("WantedBy=multi-user.target\n")
	} else {
		b.WriteString("WantedBy=default.target\n")
	}
	return b.String()
}

// systemdQuote quotes a path for ExecStart.
//
// Paths with spaces are rare here but not impossible (~/.local/share under a
// home directory with a space). systemd splits ExecStart on whitespace and
// honors double quotes, so " and \ need escaping when quoting.
//
// `%` and `$` are escaped UNCONDITIONALLY: systemd expands `%h`/`%u` style
// specifiers and `$VAR` in ExecStart whether or not the argument is quoted, so a
// path containing either byte would silently become a different path. `%%` and
// `$$` are systemd's literal forms.
func systemdQuote(s string) string {
	r := strings.NewReplacer(`%`, `%%`, `$`, `$$`, `\`, `\\`, `"`, `\"`)
	escaped := r.Replace(s)
	if !strings.ContainsAny(s, " \t\"'\\") {
		return escaped
	}
	return `"` + escaped + `"`
}

// --- systemctl plumbing -----------------------------------------------------

// resolveRealExecutable answers "which file on disk is the server binary that
// is running right now", even when started through the npm launcher.
//
// The npm shim spawns the platform binary as a child, so os.Executable only
// sees node. The child inherits the shim's environment, and the launcher passes
// CLAWBENCH_BINARY_PATH plus the resolved platform bin directory down whenever
// it is not already set, so the server can read its own path back off the
// environment. CLAWBENCH_BINARY_PATH wins because an explicit override is what
// the launcher itself would have run.
//
// A path taken from the environment is only trusted if it is an executable
// file; anything else falls back to os.Executable, so a stale variable in some
// shell cannot make the unit pin a path that does not exist.
func resolveRealExecutable() (string, error) {
	for _, key := range []string{"CLAWBENCH_BINARY_PATH", "CLAWBENCH_PLATFORM_BIN_DIR"} {
		v := os.Getenv(key)
		if v == "" {
			continue
		}
		candidate := v
		if key == "CLAWBENCH_PLATFORM_BIN_DIR" {
			candidate = filepath.Join(v, "clawbench")
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return executablePath()
}

// runCommand is the single shell-out point, so tests can stub it.
var runCommand = func(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// hasSystemd reports whether systemctl exists and a manager answers.
func hasSystemd(system bool) bool {
	args := []string{"show-environment"}
	if !system {
		args = append([]string{"--user"}, args...)
	}
	if _, err := runCommand("systemctl", args...); err != nil {
		return false
	}
	return true
}

// --- the three actions ------------------------------------------------------

// resolveServiceBinary decides which path the unit will pin, and refuses a
// --binary that would not survive an upgrade.
//
// --binary overrides the path pinned into the unit. Ordinary installs do not
// need it: the running binary (or the npm binary it was launched from, see
// resolveRealExecutable) is already known. It is the escape hatch for a binary
// that was put somewhere deliberately outside PATH.
//
// It returns three things:
//
//	exe          the real server binary (the refusal message quotes it)
//	pinTarget    the path written into ExecStart when it is not versioned
//	isVersioned  pinTarget lives inside node_modules and needs a stable copy
func resolveServiceBinary(args []string) (exe, pinTarget string, isVersioned bool, code int) {
	overrideBin := ""
	for i := range args {
		if (args[i] == "--binary" || args[i] == "-b") && i+1 < len(args) {
			overrideBin = args[i+1]
		} else if strings.HasPrefix(args[i], "--binary=") {
			overrideBin = strings.TrimPrefix(args[i], "--binary=")
		}
	}
	exe, err := resolveRealExecutable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "读不到当前程序路径: %v\n", err)
		return "", "", false, 1
	}
	if overrideBin == "" {
		return exe, exe, isVersionedInstallPath(exe), 0
	}
	abs, absErr := filepath.Abs(overrideBin)
	if absErr != nil {
		fmt.Fprintf(os.Stderr, "--binary 路径无效: %v\n", absErr)
		return "", "", false, 1
	}
	info, statErr := os.Stat(abs)
	if statErr != nil {
		fmt.Fprintf(os.Stderr, "--binary 指向的文件不存在: %v\n", statErr)
		return "", "", false, 1
	}
	if info.Mode()&0o111 == 0 {
		fmt.Fprintf(os.Stderr, "--binary 指向的文件没有执行权限: %s\n  chmod +x %s\n", abs, abs)
		return "", "", false, 1
	}
	return exe, abs, isVersionedInstallPath(abs), 0
}

// isVersionedInstallPath reports whether path looks like an npm package
// directory, where the real binary sits under a directory that carries the
// version and is replaced wholesale on upgrade.
func isVersionedInstallPath(path string) bool {
	norm := filepath.ToSlash(path)
	if strings.Contains(norm, "node_modules/") {
		return true
	}
	// npm 前缀布局：<prefix>/lib/node_modules/@scope/pkg/bin/clawbench
	if strings.Contains(norm, "/lib/node_modules/") {
		return true
	}
	return false
}

// pickServiceScope probes both systemd scopes and decides which one to install
// into, asking only when both work.
//
// 系统级探测和用户级探测分开：容器里 systemctl 也是存在的，只是不该用。
func pickServiceScope(isRoot bool) (system bool, code int) {
	systemdUser := hasSystemd(false)
	systemdSystem := hasSystemd(true)
	if isRoot {
		systemdUser = false
	}
	if !systemdUser && !systemdSystem {
		fmt.Fprintln(os.Stderr, "这台机器上没有可用的 systemd（systemctl 调用失败），装不了服务。")
		return false, 1
	}
	// 只有一条路可行就直接走，不拿多余的问题烦人。
	switch {
	case systemdUser && systemdSystem:
		return promptBool("装成系统级服务（开机就启动，需要 sudo）吗？选否则装成当前用户的服务（登录后启动）", isRoot), 0
	case systemdSystem:
		return true, 0
	default:
		return false, 0
	}
}

// resolveServiceIdentity answers which HOME and User= the unit gets.
func resolveServiceIdentity(system bool) (home, user string, code int) {
	home, homeErr := userHomeDir()
	if homeErr != nil || home == "" {
		fmt.Fprintln(os.Stderr, "读不到 HOME，无法写服务文件。")
		return "", "", 1
	}
	if !system {
		return home, "", 0
	}
	user = os.Getenv("SUDO_USER")
	if user == "" {
		user = os.Getenv("USER")
	}
	if user == "" {
		user = "root"
	}
	// 用 sudo 跑：HOME 现在是 /root，真实用户的家目录要另算。
	if user != "root" {
		if h := lookupHome(user); h != "" {
			home = h
		}
	}
	return home, user, 0
}

func runServiceInstall(args []string) int {
	exe, _, versioned, code := resolveServiceBinary(args)
	if code != 0 {
		return code
	}
	dataDir := model.DataDir
	if dataDir == "" {
		home, _ := userHomeDir()
		dataDir = filepath.Join(home, ".clawbench")
	}
	isRoot := geteuid() == 0

	stableCopy := ""
	if versioned {
		home, _ := userHomeDir()
		stableCopy = servicePinnedBinary(home)
	}
	exeResolved, outcome := decideServiceInstall(exe, versioned, stableCopy, isContainer(), model.ManagedByEmbedder)
	if !outcome.ok {
		fmt.Fprintln(os.Stderr, "无法注册为服务：")
		fmt.Fprintln(os.Stderr, outcome.reason)
		return 1
	}

	system, code := pickServiceScope(isRoot)
	if code != 0 {
		return code
	}
	home, user, code := resolveServiceIdentity(system)
	if code != 0 {
		return code
	}

	unitDir := filepath.Join(home, ".config", "systemd", "user")
	if system {
		unitDir = "/etc/systemd/system"
	}

	unit := buildUnitFile(exeResolved, dataDir, user, home)
	unitPath := filepath.Join(unitDir, serviceUnitName)

	printUnitPreview(unitPath, outcome.note, unit)
	if !promptBool("继续吗", true) {
		fmt.Println("已取消。")
		return 1
	}

	if versioned {
		// Copy the running version out to the fixed path BEFORE the unit
		// points at it: a unit that names a file which does not exist fails
		// with status=203/EXEC and crash-loops for ten minutes.
		if err := pinServiceBinary(exe, exeResolved); err != nil {
			fmt.Fprintf(os.Stderr, "把二进制复制到 %s 失败: %v\n", exeResolved, err)
			return 1
		}
	}

	if !commitUnitFile(unitPath, unit, system) {
		return 1
	}

	if code := enableServiceUnit(system); code != 0 {
		return code
	}

	printInstallSummary(system, versioned)
	return 0
}

// printUnitPreview shows the unit that is about to be written, and the note
// explaining a non-obvious choice (the npm copy), before asking to continue.
func printUnitPreview(unitPath, note, unit string) {
	fmt.Println("即将写入服务文件：")
	fmt.Println("  " + unitPath)
	if note != "" {
		fmt.Println()
		fmt.Println(note)
	}
	fmt.Println()
	fmt.Println(unit)
}

// commitUnitFile writes the unit, or — for a system-scope install without
// root — prints the two sudo commands the user has to run themselves.
// Returns false when nothing usable was written.
func commitUnitFile(unitPath, unit string, system bool) bool {
	err := writeUnitFile(unitPath, unit)
	if err == nil {
		return true
	}
	if system && os.IsPermission(err) {
		// Not root: we cannot write /etc and we cannot ask for a sudo
		// password (no controlling terminal). Hand the two steps over
		// instead of failing with a bare permission error.
		fmt.Fprintln(os.Stderr, "没有写 /etc/systemd/system 的权限。请用 sudo 执行下面两条命令完成注册：")
		fmt.Fprintln(os.Stderr)
		fmt.Fprintf(os.Stderr, "  sudo tee %s >/dev/null <<'EOF'\n%sEOF\n\n", unitPath, unit)
		fmt.Fprintf(os.Stderr, "  sudo systemctl daemon-reload && sudo systemctl enable --now %s\n", serviceUnitName)
		return false
	}
	fmt.Fprintf(os.Stderr, "写服务文件失败: %v\n", err)
	return false
}

func printInstallSummary(system, versioned bool) {
	fmt.Println()
	fmt.Println("已注册。查看状态：clawbench service status")
	if versioned {
		fmt.Println()
		fmt.Println("注意：升级 ClawBench 后，再执行一次 clawbench service install，服务才会用上新版本。")
	}
	if !system {
		fmt.Println()
		fmt.Println("提示：用户级服务跟随登录，注销后就停了。想让它没登录时也跑，执行一次：")
		fmt.Printf("  sudo loginctl enable-linger %s\n", userOrFallback())
	}
	fmt.Println()
	fmt.Println("注意：当前这个手动启动的进程还占着数据目录和端口，请把它停掉，systemd 才能接管。")
}

// enableServiceUnit runs the two systemctl steps, or hands them to the user
// when a system-scope install needs a sudo password this process cannot ask for.
func enableServiceUnit(system bool) int {
	prefix := []string{}
	if system {
		if geteuid() != 0 {
			// 用户选了系统级但不是 root：只能靠 sudo，而 sudo 需要密码，
			// 本进程没有终端密码框。把命令交出去，让用户自己执行。
			fmt.Println()
			fmt.Println("系统级服务需要 root 权限，请执行下面这条命令完成注册：")
			fmt.Println()
			fmt.Printf("  sudo systemctl daemon-reload && sudo systemctl enable --now %s\n", serviceUnitName)
			fmt.Println()
			fmt.Println("如果写文件也提示权限不足，请把上面的服务文件内容用 sudo 写到该路径。")
			return 0
		}
	} else {
		prefix = []string{"--user"}
	}

	if code := runSystemctl(prefix, "daemon-reload"); code != 0 {
		return code
	}
	return runSystemctl(prefix, "enable", "--now", serviceUnitName)
}

func runServiceUninstall() int {
	system := false
	if geteuid() == 0 {
		system = true
	} else if _, err := os.Stat("/etc/systemd/system/" + serviceUnitName); err == nil {
		system = true
	}
	home, _ := userHomeDir()
	unitPath := filepath.Join(home, ".config", "systemd", "user", serviceUnitName)
	prefix := []string{"--user"}
	if system {
		unitPath = "/etc/systemd/system/" + serviceUnitName
		prefix = nil
	}
	if _, err := os.Stat(unitPath); err != nil {
		fmt.Printf("没有找到服务文件（%s），可能本来就没装。\n", unitPath)
		return 0
	}
	runSystemctl(prefix, "disable", "--now", serviceUnitName)
	if err := os.Remove(unitPath); err != nil {
		fmt.Fprintf(os.Stderr, "删除 %s 失败: %v\n", unitPath, err)
		return 1
	}
	runSystemctl(prefix, "daemon-reload")
	fmt.Println("已卸载。数据目录没有动。")
	return 0
}

func runServiceStatus() int {
	home, _ := userHomeDir()
	found := false
	for _, u := range []struct {
		label    string
		unitPath string
		prefix   []string
	}{
		{"用户级", filepath.Join(home, ".config", "systemd", "user", serviceUnitName), []string{"--user"}},
		{"系统级", "/etc/systemd/system/" + serviceUnitName, nil},
	} {
		if _, err := os.Stat(u.unitPath); err != nil {
			continue
		}
		found = true
		fmt.Printf("%s服务：已注册（%s）\n", u.label, u.unitPath)
		out, err := runCommand("systemctl", append(append([]string{}, u.prefix...), "is-active", serviceUnitName)...)
		if err != nil && out == "" {
			fmt.Println("  状态：查询失败（systemctl 不可用或没有权限）")
			continue
		}
		if out == "" {
			fmt.Println("  状态：未知（systemctl 没有返回结果）")
		} else {
			fmt.Printf("  状态：%s\n", out)
		}
		if detail, dErr := runCommand("systemctl", append(append([]string{}, u.prefix...), "show", "-p", "MainPID", serviceUnitName)...); dErr == nil && detail != "" {
			fmt.Println("  " + detail)
		}
	}
	if !found {
		fmt.Println("当前没有注册为 systemd 服务。注册：clawbench service install")
	}
	return 0
}

// --- helpers ----------------------------------------------------------------

func runSystemctl(prefix []string, args ...string) int {
	full := append(append([]string{}, prefix...), args...)
	if out, err := runCommand("systemctl", full...); err != nil {
		fmt.Fprintf(os.Stderr, "systemctl %s 失败: %v\n%s\n", strings.Join(full, " "), err, out)
		return 1
	}
	return 0
}

func writeUnitFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

// promptBool asks a yes/no question on stdin. A non-interactive stdin (piped,
// cron, CI) answers with the default instead of blocking forever.
func promptBool(question string, def bool) bool {
	defText := "Y/n"
	if !def {
		defText = "y/N"
	}
	fmt.Printf("%s [%s] ", question, defText)
	line, err := bufio.NewReader(serviceStdin).ReadString('\n')
	if err != nil && err != io.EOF {
		return def
	}
	line = strings.ToLower(strings.TrimSpace(line))
	switch line {
	case "y", "yes", "是":
		return true
	case "n", "no", "否":
		return false
	case "":
		return def
	}
	return def
}

// lookupHome resolves a user's home directory via getent, avoiding cgo.
func lookupHome(user string) string {
	out, err := runCommand("getent", "passwd", user)
	if err != nil {
		return ""
	}
	parts := strings.Split(out, ":")
	if len(parts) < 6 {
		return ""
	}
	return parts[5]
}

func userOrFallback() string {
	if u := os.Getenv("SUDO_USER"); u != "" {
		return u
	}
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "$(id -un)"
}
