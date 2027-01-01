// Command genmodelcatalog 在编译前抓一份 models.dev 的模型目录快照，作为内置兜底
// 打进二进制（internal/model/builtin_catalog.json）。
//
// 为什么需要：模型能不能看图（以及上下文窗口、价格）全靠这份目录。内网环境下载
// 不到 https://models.dev/api.json 时目录是空的，内置智能体会把每个模型都当成不能
// 看图。把构建时抓到的那份内置进去，离线也能认出常见模型。
//
// 只在发布流水线（.github/workflows/release.yml）的 Go 编译 job 里、go build 之前
// 运行；build.sh 不跑，本地构建用仓库里已提交的那份。
//
// 下载失败不报错：沿用仓库里已有的快照并打印警告，不让一次网络抖动拦下一次发布。
//
// 用法（在仓库根目录）：
//
//	go run ./internal/cmd/genmodelcatalog
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"clawbench/internal/model"
)

const (
	defaultURL = "https://models.dev/api.json"
	defaultOut = "internal/model/builtin_catalog.json"
)

func main() {
	url := flag.String("url", defaultURL, "模型目录地址")
	out := flag.String("out", defaultOut, "写出的内置快照路径")
	flag.Parse()

	if err := run(*url, *out); err != nil {
		fmt.Fprintf(os.Stderr, "genmodelcatalog: %v\n", err)
		os.Exit(1)
	}
}

func run(url, out string) error {
	body, err := fetch(url)
	if err != nil {
		if _, statErr := os.Stat(out); statErr == nil {
			fmt.Fprintf(os.Stderr, "genmodelcatalog: 下载失败，沿用已有快照 %s: %v\n", out, err)
			return nil
		}
		return fmt.Errorf("下载失败且没有已有快照: %w", err)
	}
	cat, err := model.ParseCatalogDocument(body)
	if err != nil {
		return err
	}
	cat.Source = url
	data, err := model.MarshalCatalog(cat)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	tmp := out + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, out); err != nil {
		return err
	}
	models := 0
	for _, p := range cat.Providers {
		models += len(p.Models)
	}
	fmt.Printf("genmodelcatalog: wrote %s (%d providers, %d models, %d bytes)\n",
		out, len(cat.Providers), models, len(data))
	return nil
}

func fetch(url string) ([]byte, error) {
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		// A local path is accepted too, so a mirror file can be used by hand.
		return os.ReadFile(url)
	}
	client := &http.Client{Timeout: 90 * time.Second}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 32<<20))
}
