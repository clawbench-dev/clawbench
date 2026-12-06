#!/usr/bin/env bash
# Syncs the browser SDK into the Go copy the server embeds, then checks the
# output for drift. Run after editing sdk/js/client.js.
#
# 平台要把 SDK 发出去，而 go:embed 不能引用包目录之外的文件，所以
# internal/handler/appclient/client.js 是 sdk/js/client.js 的生成副本。
# 这里只做两件事：拷过去、把结果钉住（文件头写一行生成标记）。
# 副本是否过期由 `go test ./internal/handler/appclient/ -run TestScriptIsGeneratedFromSDK`
# 判定（见 internal/handler/appclient/client_test.go），CI 的 `go test` 会跑到这条。
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
src="$root/sdk/js/client.js"
dst="$root/internal/handler/appclient/client.js"
stamp="// Code generated from sdk/js/client.js by scripts/sync-app-sdk.sh; DO NOT EDIT."

if [[ ! -f "$src" ]]; then
  echo "missing $src" >&2
  exit 1
fi

tmp="$(mktemp)"
{
  echo "$stamp"
  cat "$src"
} >"$tmp"
mv "$tmp" "$dst"
echo "synced $dst"
