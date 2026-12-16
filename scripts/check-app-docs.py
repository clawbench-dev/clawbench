#!/usr/bin/env python3
"""Checks that the app development docs only mention capabilities that exist.

能力名出现在文档里但不在平台能力表里，读文档的人照着写清单，装应用时却报
"未知能力"。这里把 `hosted-apps-dev/docs/*.md` 里出现的 `xxx.yyy` 形态的能力名和
能力表对照：表里没有的必须是已知的非能力词（例如文件名、域名），否则报错。

用法：python3 scripts/check-app-docs.py
"""
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
TABLE = ROOT / "internal" / "apphost" / "workspace.go"
DOCS = ROOT / "hosted-apps-dev" / "docs"

# 只认"看起来像能力名"的词。两条线索把它和文件名、域名、变量区分开：
#   - 出现在反引号或双引号里（文档示范能力名时的固定写法）；
#   - 或者整行是在写清单的 capabilities 数组。
# 只看 `xxx.yyy` 形态会把 main.go、github.com 这类东西全抓进来。
CAPABILITY = re.compile(r"[`\"]([a-z]+(?:-[a-z]+)?\.[a-z]+)[`\"]")


# 文档里同样用反引号写、但不是能力名的词。
NON_CAPABILITY = {
    "window.clawbench",
    # 页面里的 JS 接口（和 window.clawbench 一类），不是清单能力名
    "clawbench.outbound",
    "host.request",
    # Python 标准库模块名
    "http.server",
    # 清单里卡片的字段名
    "demo.attributes",
    "demo.data",
}
HOST_PREFIXES = ("ctx.", "window.", "this.", "result.", "err.", "console.")
FILE_SUFFIXES = (".mod", ".md", ".json", ".go", ".js", ".mjs", ".html", ".svg", ".log", ".txt", ".pdf", ".png", ".yaml", ".yml", ".d.ts")


def table_capabilities() -> set[str]:
    text = TABLE.read_text(encoding="utf-8")
    return set(re.findall(r'Capability[A-Za-z]+\s*=\s*"([^"]+)"', text))


def main() -> int:
    known = table_capabilities()
    if not known:
        print("could not read the capability table", file=sys.stderr)
        return 2
    bad = []
    for path in sorted(DOCS.glob("*.md")):
        for match in CAPABILITY.finditer(path.read_text(encoding="utf-8")):
            name = match.group(1)
            if name in NON_CAPABILITY or name.startswith(HOST_PREFIXES) or name.endswith(FILE_SUFFIXES):
                continue
            if name not in known:
                bad.append(f"{path.relative_to(ROOT)}: {name}")
    if bad:
        print("docs mention capabilities that are not in the table:", file=sys.stderr)
        for line in bad:
            print("  " + line, file=sys.stderr)
        return 1
    print(f"app docs match {len(known)} capabilities")
    return 0


if __name__ == "__main__":
    sys.exit(main())
