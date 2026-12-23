import { describe, expect, it } from 'vitest'
import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * Guard for the one-line installers (`scripts/install.sh` / `install.ps1`).
 *
 * These two files are the first thing a new user runs, and they are shipped
 * from the landing site rather than from the npm package — so nothing else in
 * the repo exercises them. A silent break here (a typo in the mirror URL, a
 * missing `--prefix`, a shell syntax error) only surfaces when a stranger
 * pipes the script into their shell.
 *
 * The checks are deliberately split:
 *   - install.sh gets a real `bash -n` parse (cheap, catches the whole class of
 *     syntax breakage that a text assertion cannot).
 *   - Everything else is a text invariant: the exact strings the install
 *     depends on (mirror host, package name, prefix flag) and the wiring in the
 *     two landing workflows that publishes them.
 */

function repoPath(rel: string): string {
  for (const base of [process.cwd(), resolve(process.cwd(), '..')]) {
    const p = resolve(base, rel)
    if (existsSync(p)) return p
  }
  throw new Error(`${rel} not found from cwd: ${process.cwd()}`)
}

const INSTALL_SH = repoPath('scripts/install.sh')
const INSTALL_PS1 = repoPath('scripts/install.ps1')

function read(rel: string): string {
  return readFileSync(repoPath(rel), 'utf8')
}

/** Slice out the `Stage site` step body of a landing workflow. */
function stageSiteStep(workflow: string): string {
  const src = read(workflow)
  const start = src.indexOf('- name: Stage site')
  expect(start, `${workflow} 里没有 Stage site 步骤`).toBeGreaterThan(-1)
  const rest = src.slice(start)
  const next = rest.indexOf('\n      - ', 1)
  return next === -1 ? rest : rest.slice(0, next)
}

describe('install.sh', () => {
  it('通过 bash 语法检查', () => {
    expect(() => execFileSync('bash', ['-n', INSTALL_SH], { stdio: 'pipe' })).not.toThrow()
  })

  it('失败必须中断，不能把半截安装当成功', () => {
    const src = readFileSync(INSTALL_SH, 'utf8')
    expect(src).toContain('set -euo pipefail')
  })

  it('变量后不紧跟非 ASCII 字符（bash 3.2 会算错变量名边界）', () => {
    // macOS 自带的是 bash 3.2（GPLv3 之后再没升级）。它按字节推进解析变量名，
    // `$version（` 这类「变量紧跟全角标点」会被读成 `version?` 之类的名字，
    // 加上 `set -u` 直接 `unbound variable` 中止安装（issue #821）。
    // 统一写 `${var}` 就没有歧义。`bash -n` 只查语法、不做展开，抓不到这类问题。
    const src = readFileSync(INSTALL_SH, 'utf8')
    const violations = src
      .split('\n')
      .map((line, i) => ({ line, no: i + 1 }))
      .filter(({ line }) => /\$[A-Za-z_][A-Za-z0-9_]*[^\x00-\x7F]/.test(line))
      .map(({ line, no }) => `${no}: ${line.trim()}`)
    expect(violations, `这些行的 $变量 后面紧跟了非 ASCII 字符，请改成 \${var}`).toEqual([])
  })

  it('Node.js 和 clawbench 都装进自己的目录，不写系统目录', () => {
    const src = readFileSync(INSTALL_SH, 'utf8')
    // npm 全局前缀必须是显式的：不传 --prefix 就会往系统 node 的前缀里装，
    // 非 root 用户大概率 EACCES，而我们的 PATH 里也找不到它。
    expect(src).toContain('--prefix "$NPM_PREFIX"')
    expect(src).toContain('@xulongzhe/clawbench')
    expect(src).toContain('XDG_DATA_HOME')
    // 不能真的调用 sudo（这个词只应出现在「别用 sudo」的警告文案里）
    expect(src).not.toMatch(/^\s*sudo\s/m)
  })

  it('国内镜像和官方源都留了退路', () => {
    const src = readFileSync(INSTALL_SH, 'utf8')
    expect(src).toContain('registry.npmmirror.com')
    expect(src).toContain('https://nodejs.org/dist')
    expect(src).toContain('https://registry.npmjs.org')
  })

  it('解压完要确认 Node 真能跑，不能拿空版本号报成功', () => {
    // 最小化的 Linux（容器、server 版）常缺 libatomic1，Node 官方二进制解压完
    // 一跑就 "error while loading shared libraries"。之前的写法是直接
    // ok "Node.js $(node -v) 已就位"，于是打出一行「✓ Node.js  已就位」
    // （版本号是空的），直到 npm 才炸出一句没有指向性的错。
    const src = readFileSync(INSTALL_SH, 'utf8')
    expect(src).toContain('node_runtime_error')
    expect(src).toContain('libatomic1')
    expect(src).toMatch(/if ! installed_version="\$\(node -v 2>&1\)"/)
  })

  it('版本检查失败时把 stderr 一起打出来', () => {
    // 平台包缺失 / 动态库缺失时，真正的原因只在 stderr 里。之前的
    // `clawbench --version 2>/dev/null` 把这条唯一的线索扔了，用户只看到
    // 一句「多半是平台包没装上」。
    const src = readFileSync(INSTALL_SH, 'utf8')
    expect(src).toMatch(/if ! version="\$\(clawbench --version 2>&1\)"/)
    expect(src).toContain('$version')
    // 打印实际装上的版本（npm 可能解析到比 request 更新的版本）
    expect(src).toContain('actual_version="${version#clawbench }"')
  })

  it('支持固定版本，并在收尾写明卸载方式', () => {
    const src = readFileSync(INSTALL_SH, 'utf8')
    expect(src).toContain('CLAWBENCH_VERSION')
    expect(src).toMatch(/NPM_SPEC="\$NPM_PACKAGE@\$CLAWBENCH_VERSION"/)
    expect(src).toContain('--uninstall')
    expect(src).toMatch(/json_lts_versions\(\).*"lts":"/s)
  })

  it('PATH 只写一次（重复执行不会把 rc 文件撑爆）', () => {
    // 标记字符串只有一份常量（RC_MARKER），写入与检查都用它——
    // 两处各写一份字面量就会在改名时悄然分成两个标记。
    const src = readFileSync(INSTALL_SH, 'utf8')
    expect(src).toContain("RC_MARKER='>>> clawbench installer >>>'")
    expect(src).toMatch(/grep -qF "\$RC_MARKER" "\$RC"/)
    // 写入与检测必须用同一个常量。允许常量定义 + 两处用户提示（warn 里
    // 告诉用户手动删哪一段），再多就说明有人在别处又写了一份字面量。
    const literals = src.match(/>>> clawbench installer >>>/g) || []
    expect(literals.length).toBeLessThanOrEqual(3)
  })
})

describe('install.ps1', () => {
  it('带 UTF-8 BOM，否则 PowerShell 5.1 会把中文按 GBK 解码', () => {
    // Windows PowerShell 5.1 读没有 BOM 的脚本时用系统 ANSI 代码页（中文机器上
    // 是 GBK）。UTF-8 的中文按 GBK 两两配对时会把后面的引号、花括号一起吃掉，
    // 报出来的是「switch 语句的子句中缺少语句块」这种跟中文毫无关系的语法错。
    // 带 BOM 时 5.1 才会按 UTF-8 解码；`irm | iex` 那条路 StreamReader 也会
    // 识别 BOM 并剥掉，所以两边都安全。
    const buf = readFileSync(INSTALL_PS1)
    expect([...buf.subarray(0, 3)]).toEqual([0xef, 0xbb, 0xbf])
  })

  it('出错就停，且不关掉用户的窗口', () => {
    const src = readFileSync(INSTALL_PS1, 'utf8')
    expect(src).toContain("$ErrorActionPreference = 'Stop'")
    // `irm | iex` 在当前窗口里执行，exit 会把窗口一起关掉，用户看不到报错
    expect(src).toMatch(/function Fail[\s\S]*?throw /)
  })

  it('同样装进用户目录并使用显式 npm 前缀', () => {
    const src = readFileSync(INSTALL_PS1, 'utf8')
    expect(src).toContain('LOCALAPPDATA')
    expect(src).toContain('--prefix $NpmPrefix')
    expect(src).toContain('@xulongzhe/clawbench')
    expect(src).toContain('registry.npmmirror.com')
  })

  it('Node.js 下载与换源重试都显示进度并设置超时', () => {
    const src = readFileSync(INSTALL_PS1, 'utf8')
    expect(src).toMatch(/function Download-Node[^}]*\$ProgressPreference = 'Continue'[^}]*Invoke-WebRequest[^\n]*-OutFile \$Destination[^\n]*-TimeoutSec [1-9]\d*/)
    expect(src.match(/Download-Node \$url \$zip/g)).toHaveLength(2)
    expect(src).not.toContain('.DownloadFile(')
    expect(src).toMatch(/Write-Warn "镜像下载失败：\$\(\$_\.Exception\.Message\)/)
  })

  it('npm 安装显示网络日志并限制请求超时和重试次数', () => {
    const src = readFileSync(INSTALL_PS1, 'utf8')
    const install = src.match(/& \$npmCmd install -g \$npmSpec[^]*?--no-audit/)?.[0]
    expect(install).toContain('--loglevel verbose')
    expect(install).toContain('--fetch-retries 1')
    expect(install).toContain('--fetch-timeout 300000')
  })

  it('走用户级 PATH，不碰系统环境变量', () => {
    const src = readFileSync(INSTALL_PS1, 'utf8')
    expect(src).toContain("[Environment]::SetEnvironmentVariable('Path', (($parts + $Dir) -join ';'), 'User')")
  })

  /** 非注释行（注释里提到 Invoke-WebRequest / WebClient 不算真正的调用）。 */
  function codeLines(src: string): { no: number; line: string }[] {
    return src
      .split('\n')
      .map((line, i) => ({ line, no: i + 1 }))
      .filter(({ line }) => !/^\s*#/.test(line))
  }

  it('开场 banner 在任何网络调用之前就打印出来（issue #845）', () => {
    // 以前第一条输出是「检查网络」那步的 Write-Step，而那行要等镜像 ping
    // 回来才出现。网络不通时用户面对的是一个完全静默的窗口，分不清是脚本在
    // 跑还是卡死了。banner 必须在 param 块之后、任何网络调用之前，且是顶层
    // 语句（缩进就说明它被塞进了某个函数里，开场根本不会执行到）。
    const src = readFileSync(INSTALL_PS1, 'utf8')
    const lines = src.split('\n')
    const bannerNo = lines.findIndex((l) => l.includes('ClawBench 安装脚本开始执行'))
    expect(bannerNo, '脚本里没有开场 banner').toBeGreaterThan(-1)
    expect(lines[bannerNo], '开场 banner 必须是顶层语句，不能缩进在函数里').toMatch(/^Write-Host /)
    const paramNo = lines.findIndex((l) => /^param\(/.test(l))
    expect(paramNo, '脚本里没有 param 块').toBeGreaterThan(-1)
    expect(bannerNo, 'banner 必须在 param 块之后').toBeGreaterThan(paramNo)

    const netNo = codeLines(src).findIndex(({ line }) =>
      /Invoke-WebRequest|Invoke-RestMethod|WebClient|HttpWebRequest/.test(line),
    )
    expect(netNo, '脚本里找不到任何网络调用').toBeGreaterThan(-1)
    const firstNetLine = codeLines(src)[netNo].no
    expect(bannerNo + 1, 'banner 必须早于第一个网络调用').toBeLessThan(firstNetLine)
  })

  it('每个 Invoke-WebRequest / Invoke-RestMethod 都带 -TimeoutSec', () => {
    // 无超时的网络调用在网络不通时无限期挂住，窗口零输出 —— 就是 issue #845。
    const src = readFileSync(INSTALL_PS1, 'utf8')
    const calls = codeLines(src).filter(({ line }) => /Invoke-WebRequest|Invoke-RestMethod/.test(line))
    const offenders = calls.filter(({ line }) => !/-TimeoutSec\b/.test(line))
    expect(
      offenders.map(({ no, line }) => `${no}: ${line.trim()}`),
      '这些网络调用没有超时，网络不通时会无限期挂住',
    ).toEqual([])
    // 确实有几个调用被扫到了（避免「一个都没有」时假通过）
    expect(calls.length).toBeGreaterThanOrEqual(4)
    expect(src).toMatch(/Invoke-RestMethod -Uri \$indexUrl -UseBasicParsing -TimeoutSec 30/)
    expect(src).toMatch(/Invoke-WebRequest -Uri "\$NpmRegistry\/-\/ping" -UseBasicParsing -TimeoutSec 8/)
  })

  it('文件下载自己设了超时，不再用无超时的 WebClient.DownloadFile', () => {
    const src = readFileSync(INSTALL_PS1, 'utf8')
    // WebClient.DownloadFile 既没有超时也没有进度：30MB 的 Node.js 包在慢网络
    // 下就是一整段零输出，网络不通则永远挂住。不许回来。
    const downloadFile = codeLines(src).filter(({ line }) => /\.DownloadFile\s*\(/.test(line))
    expect(
      downloadFile.map(({ no, line }) => `${no}: ${line.trim()}`),
      'WebClient.DownloadFile 无超时无进度，不能再用',
    ).toEqual([])
    // 替代品：HttpWebRequest，两处超时都要设（连接/响应 + 读字节）
    expect(src).toContain('function Save-WithProgress([string]$Uri, [string]$OutFile, [int]$TimeoutSec)')
    expect(src).toMatch(/\$request\.Timeout\s*=\s*\$TimeoutSec \* 1000/)
    expect(src).toMatch(/\$request\.ReadWriteTimeout\s*=\s*\$TimeoutSec \* 1000/)
    // 下载入口都要走它，且带上超时参数
    const usages = codeLines(src).filter(({ line }) => /Save-WithProgress -Uri/.test(line))
    expect(usages.length).toBeGreaterThanOrEqual(2)
    for (const { no, line } of usages) {
      expect(line, `${no} 行的下载调用没带 -TimeoutSec`).toContain('-TimeoutSec $DownloadTimeoutSec')
    }
  })

  it('下载过程有进度输出，下载不完整要报错', () => {
    // 用户至少要能看出「在动」。$ProgressPreference 是 SilentlyContinue，
    // Invoke-WebRequest 自带的进度条不出现，所以进度只能自己按字节数打。
    const src = readFileSync(INSTALL_PS1, 'utf8')
    const match = src.match(/function Save-WithProgress[\s\S]*?\n\}/)
    expect(match, '脚本里没有 Save-WithProgress 函数').not.toBeNull()
    const body = match![0]
    expect(body).toMatch(/Write-Host[^\n]*已下载/)
    expect(body).toContain('MB')
    expect(body).toMatch(/\$read \+= \$n/)
    // 半截 zip 不能当成功：ContentLength 已知却没收全就抛错
    expect(body).toContain('下载不完整')
  })

  it('下载失败时把 URL 和等了多久一起说清楚', () => {
    // 只有一句「下载失败」时，用户不知道是镜像的问题还是自己网络的问题，
    // 也不知道该等多久。失败文案里必须带 URL 与等待时长。
    const src = readFileSync(INSTALL_PS1, 'utf8')
    expect(src).toContain('超时 $DownloadTimeoutSec 秒）：$url')
    expect(src).toMatch(/\$waited = \[int\]\(\(\[DateTime\]::UtcNow - \$downloadStart\)\.TotalSeconds\)/)
  })
})

describe('landing 站点发布这两个脚本', () => {
  for (const workflow of [
    '.github/workflows/deploy-landing.yml',
    '.github/workflows/deploy-landing-pages.yml',
  ]) {
    it(`${workflow} 的 Stage site 复制安装脚本`, () => {
      const step = stageSiteStep(workflow)
      expect(step).toContain('scripts/install.sh')
      expect(step).toContain('scripts/install.ps1')
    })

    it(`${workflow} 在脚本变更时重新部署`, () => {
      const src = read(workflow)
      expect(src).toContain("'scripts/install.sh'")
      expect(src).toContain("'scripts/install.ps1'")
    })
  }

  it('install.ps1 声明 charset=utf-8（否则 PowerShell 5.1 会把中文解码成乱码）', () => {
    const headers = read('web/landing/_headers')
    expect(headers).toMatch(/\/install\.ps1[\s\S]*?Content-Type: text\/plain; charset=utf-8/)
  })
})
