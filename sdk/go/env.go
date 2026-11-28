package app

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
)

// 平台与 SDK 之间的约定。应用只需要读这些，不需要自己拼字符串。
const (
	// EnvPort 是平台分配给应用的端口。应用必须监听它，不能自己写死。
	EnvPort = "APP_PORT"
	// EnvWorkspace 是平台给应用的私有目录。应用只能往这里写自己的东西。
	EnvWorkspace = "APP_WORKSPACE"

	// HeaderAppID 是平台告诉应用"你被哪个应用 id 调用"（通常就是自己）。
	HeaderAppID = "X-ClawBench-App-ID"
	// HeaderToken 是应用级作用域令牌。应用回调平台时带上它。
	HeaderToken = "X-ClawBench-App-Token"
	// HeaderProject 是这次请求所属的项目路径。
	HeaderProject = "X-ClawBench-Project"
	// HeaderPlatform 是平台自己的地址。应用不该猜平台地址：换端口时会静默失效。
	HeaderPlatform = "X-ClawBench-Platform"
)

// Port 返回平台分配的端口。
//
// 没设置或不是合法端口时返回错误：一个应用监听错端口，平台会一直健康检查失败，
// 用户只看到"启动失败"，排查成本远高于这里直接说清楚。
func Port() (int, error) {
	raw := strings.TrimSpace(os.Getenv(EnvPort))
	if raw == "" {
		return 0, fmt.Errorf("%s is not set: this app must be started by ClawBench", EnvPort)
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port <= 0 || port > 65535 {
		return 0, fmt.Errorf("%s is not a valid port: %q", EnvPort, raw)
	}
	return port, nil
}

// Workspace 返回平台给应用的私有目录。
//
// 目录由平台创建；这里不替它创建——如果拿不到，说明不是平台启动的，应该失败而
// 不是悄悄写到一个默认位置。
func Workspace() (string, error) {
	dir := strings.TrimSpace(os.Getenv(EnvWorkspace))
	if dir == "" {
		return "", fmt.Errorf("%s is not set: this app must be started by ClawBench", EnvWorkspace)
	}
	return dir, nil
}

// AppID 返回这次请求归属的应用 id（平台注入的头）。
func AppID(r *http.Request) string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Header.Get(HeaderAppID))
}

// Project 返回这次请求所属的项目路径（平台注入的头）。
func Project(r *http.Request) string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Header.Get(HeaderProject))
}
