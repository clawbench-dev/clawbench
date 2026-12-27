#!/usr/bin/env bash
#
# pre-push-checks.sh — 提交 PR 前的本地预检，复刻 CI 流水线的全部检查
#
# 避免 push 后才发现远端 CI 报错，本地先跑一遍。
#
# 用法：
#   ./scripts/pre-push-checks.sh              # 全量检查
#   ./scripts/pre-push-checks.sh --skip-coverage  # 跳过覆盖率门槛（仅 lint + test + build + typecheck）
#   ./scripts/pre-push-checks.sh --skip-android    # 跳过 Android 覆盖率（无 JDK/Android SDK 时）
#   ./scripts/pre-push-checks.sh --fix             # 对 golangci-lint 传 --fix 自动修复
#
# 退出码：0 = 全部通过，1 = 有检查失败

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$ROOT_DIR"

# 默认参数
SKIP_COVERAGE=false
SKIP_ANDROID=false
FIX_MODE=""
FAILED=()
PASSED=()

# 颜色输出
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BOLD='\033[1m'
NC='\033[0m'

for arg in "$@"; do
    case "$arg" in
        --skip-coverage)  SKIP_COVERAGE=true ;;
        --skip-android)   SKIP_ANDROID=true ;;
        --fix)            FIX_MODE="--fix" ;;
        --help|-h)
            echo "用法: $0 [--skip-coverage] [--skip-android] [--fix] [--help]"
            echo ""
            echo "  --skip-coverage   跳过覆盖率门槛检查"
            echo "  --skip-android    跳过 Android 覆盖率检查"
            echo "  --fix             golangci-lint --fix 自动修复"
            echo "  --help            显示帮助"
            exit 0
            ;;
        *)
            echo "未知参数: $arg"
            exit 1
            ;;
    esac
done

run_check() {
    local name="$1"
    shift
    echo -e "${BOLD}━━━ $name ━━━${NC}"
    echo "  命令: $*"
    echo ""
    if "$@"; then
        echo -e "${GREEN}✅ $name 通过${NC}"
        PASSED+=("$name")
    else
        echo -e "${RED}❌ $name 失败${NC}"
        FAILED+=("$name")
    fi
    echo ""
}

# ─── 0. Frontend build ───
# CI builds the frontend (and copies it into internal/frontend/dist) BEFORE
# every Go step: `//go:embed all:dist` is resolved at compile time, so
# golangci-lint / go test / go vet / go build all fail with "pattern all:dist:
# no matching files found" on a fresh checkout that has never been built.
# Keep the same order here so the script actually mirrors the pipeline.
if command -v npx >/dev/null 2>&1 && [ -f "$ROOT_DIR/package.json" ]; then
    if [ ! -d "$ROOT_DIR/node_modules" ]; then
        echo -e "${YELLOW}⚠️  node_modules 不存在，先运行 npm ci...${NC}"
        npm ci
        echo ""
    fi
    run_check "Build (Frontend)" npm run build
    rm -rf internal/frontend/dist
    cp -r .clawbench-web internal/frontend/dist
else
    echo -e "${YELLOW}⚠️  跳过 Frontend build（未找到 npm/package.json）${NC}"
    echo ""
fi

# ─── 1. golangci-lint ───
if [ -n "$FIX_MODE" ]; then
    run_check "Lint (Go)" "$SCRIPT_DIR/lint-go.sh" "$FIX_MODE"
else
    run_check "Lint (Go)" "$SCRIPT_DIR/lint-go.sh"
fi

# ─── 2. Go test ───
# -timeout matches CI: the per-binary default is 10 min and internal/service
# already runs 271–464 s on the Windows runner, so the default turns a slow
# machine into a red build. See the note on the `Go test` step in ci.yml.
run_check "Test (Go)" go test -timeout 20m ./...

# The `go test` above carries no build tags, so `//go:build integration` suites
# are never compiled. CI has a separate "Compile integration tests" step; this
# is the same type-check locally, without starting any process or backend.
run_check "Vet (integration tags)" go vet -tags integration ./...

# 前端 SDK 是独立的 npm 包：根目录的 vitest 不会进去，不单独跑就等于没有测试。
# （Go SDK 已删除，见 sdk/README.md：应用后端用标准库直接发请求。）
if [ -f "$ROOT_DIR/sdk/js/package.json" ]; then
    run_check "Test (JS SDK)" npm --prefix "$ROOT_DIR/sdk/js" test
fi

# 示例应用也是独立模块：根目录的 go test 不会进去，但它手写的那套平台交互
# （请求头、APP_PORT、回调平台）是文档教给作者的唯一范本，坏了说明文档已经对不上。
#
# 只剩 hosted-apps-dev/todo-app：demo-app 与 demo-app-lite 已删除。留着两个功能重叠的
# 示例，代价是每次改协议都要改三处，而它们教的东西脚手架已经覆盖了。
if [ -f "$ROOT_DIR/hosted-apps-dev/todo-app/go.mod" ]; then
    run_check "Test (todo example)" bash -c 'cd "$1" && go test -count=1 ./...' _ "$ROOT_DIR/hosted-apps-dev/todo-app"
fi

# ─── 3. Go build ───
# 出厂技能在编译前生成（手册的唯一标准是 docs/user-guide/）。漏了这一步的
# 本地二进制会不带用户手册，而 CI 跑过同一命令，所以这里也跑一次。
run_check "Generate shipped skills" go run ./internal/cmd/genshippedskills
run_check "Build (Go)" go build ./cmd/server

# ─── 4. Frontend typecheck ───
if command -v npx >/dev/null 2>&1 && [ -f "$ROOT_DIR/package.json" ]; then
    # 确保 node_modules 存在
    if [ ! -d "$ROOT_DIR/node_modules" ]; then
        echo -e "${YELLOW}⚠️  node_modules 不存在，先运行 npm ci...${NC}"
        npm ci
        echo ""
    fi
    run_check "Typecheck (Frontend)" npm run typecheck
    # Plain-JS `<script setup>` blocks are invisible to vue-tsc, and TS syntax
    # in them is valid JS that only throws at runtime — see the script's header.
    run_check "Guard (plain-JS script blocks)" node scripts/check-js-script-blocks.mjs
    # stylelint (and eslint) are declared in web/package.json, not the root,
    # so `npx stylelint` run from web/ needs web/node_modules. CI's
    # lint-frontend job does `cd web && npm ci` for exactly this reason.
    if [ ! -d "$ROOT_DIR/web/node_modules" ]; then
        echo -e "${YELLOW}⚠️  web/node_modules 不存在，先运行 web/npm ci...${NC}"
        (cd web && npm ci)
        echo ""
    fi
    run_check "Lint (CSS)" npm run lint:css
else
    echo -e "${YELLOW}⚠️  跳过 Frontend typecheck（未找到 npm/node_modules）${NC}"
    echo ""
fi

# ─── 5. Go coverage gate ───
if [ "$SKIP_COVERAGE" = false ]; then
    run_check "Coverage Gate (Go)" "$SCRIPT_DIR/check-go-coverage.sh"
else
    echo -e "${YELLOW}⚠️  跳过 Go 覆盖率门槛（--skip-coverage）${NC}"
    echo ""
fi

# ─── 6. Frontend coverage gate ───
if [ "$SKIP_COVERAGE" = false ]; then
    if command -v npx >/dev/null 2>&1 && [ -f "$ROOT_DIR/package.json" ]; then
        run_check "Coverage Gate (Frontend)" "$SCRIPT_DIR/check-frontend-coverage.sh"
    else
        echo -e "${YELLOW}⚠️  跳过 Frontend 覆盖率门槛（未找到 npm）${NC}"
        echo ""
    fi
else
    echo -e "${YELLOW}⚠️  跳过 Frontend 覆盖率门槛（--skip-coverage）${NC}"
    echo ""
fi

# ─── 7. Android lint (AppLog enforcement) ───
if [ -d "$ROOT_DIR/android" ]; then
    run_check "Lint (Android)" "$SCRIPT_DIR/lint-android.sh"
else
    echo -e "${YELLOW}⚠️  跳过 Android lint（未找到 android/）${NC}"
    echo ""
fi

# ─── 8. Android coverage gate ───
if [ "$SKIP_COVERAGE" = false ] && [ "$SKIP_ANDROID" = false ]; then
    if command -v java >/dev/null 2>&1 && [ -d "$ROOT_DIR/android" ]; then
        run_check "Coverage Gate (Android)" "$SCRIPT_DIR/check-android-coverage.sh"
    else
        echo -e "${YELLOW}⚠️  跳过 Android 覆盖率门槛（未找到 java 或 android/）${NC}"
        echo ""
    fi
else
    if [ "$SKIP_ANDROID" = true ]; then
        echo -e "${YELLOW}⚠️  跳过 Android 覆盖率门槛（--skip-android）${NC}"
        echo ""
    fi
fi

# The frontend build ran first (step 0) because the Go steps embed its output.

# ─── 汇总 ───
echo -e "${BOLD}════════════════════════════════════════${NC}"
echo -e "${BOLD}预检结果汇总${NC}"
echo -e "${BOLD}════════════════════════════════════════${NC}"
echo ""

if [ ${#PASSED[@]} -gt 0 ]; then
    echo -e "${GREEN}通过 (${#PASSED[@]}):${NC}"
    for name in "${PASSED[@]}"; do
        echo -e "  ${GREEN}✅ $name${NC}"
    done
fi

if [ ${#FAILED[@]} -gt 0 ]; then
    echo ""
    echo -e "${RED}失败 (${#FAILED[@]}):${NC}"
    for name in "${FAILED[@]}"; do
        echo -e "  ${RED}❌ $name${NC}"
    done
    echo ""
    echo -e "${RED}${BOLD}预检未通过，请修复后再 push/创建 PR${NC}"
    exit 1
else
    echo ""
    echo -e "${GREEN}${BOLD}全部预检通过，可以安全 push/创建 PR${NC}"
    exit 0
fi
