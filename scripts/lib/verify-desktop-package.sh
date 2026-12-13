#!/usr/bin/env bash
#
# Assert what a desktop package contains, before it is published.
#
# Usage:
#   verify-desktop-package.sh thin       <zip>...
#   verify-desktop-package.sh integrated <zip>...
#
# Two properties have to hold, and both have failed in a published release at
# least once:
#
#   thin       — carries NO server binary anywhere. The thin package connects to
#                a server on another machine; one inside it silently turns every
#                install into the integrated one (~150MB larger, and the app
#                starts a local server the user never asked for). v0.152.0 and
#                v0.153.0 both shipped this on Windows x64 and Linux x64.
#
#   integrated — carries the server binary, in the place the app looks for it,
#                and NOT under `resources/` (a server there is invisible until
#                launch, when the app opens to an error dialog every time).
#
# Where that is depends on the platform, because the macOS package cannot put it
# inside the signed bundle:
#
#   Windows / Linux   server/<exe>              (electron-builder extraFiles)
#   macOS             <arch>/server/<exe>       (sibling of ClawBench.app)
#
# Why one script instead of an assertion per platform: the check was written out
# four times (Linux x64, Linux arm64, Windows, macOS), each with a different tool
# — `unzip -l` on Linux/macOS, .NET's ZipFile on Windows. A rule that only holds
# on some platforms is how the thin check ended up missing on macOS entirely.
# One implementation also means details like the leading `./` that `zip -r` puts
# on entries are handled once.
set -euo pipefail

die() { echo "verify-desktop-package: $*" >&2; exit 1; }

mode="${1:-}"
case "$mode" in
  thin|integrated|executable) shift ;;
  *) die "usage: verify-desktop-package.sh <thin|integrated|executable> <zip>..." ;;
esac

[ $# -ge 1 ] || die "no package given"
command -v python3 >/dev/null 2>&1 || die "missing required tool: python3"

# Entry names, one per line.
#
# Python rather than `unzip -l`: the Windows runner image has no `unzip` under
# Git Bash, and `unzip -l`'s header/summary lines make a grep judgement depend on
# the build. Reading the central directory directly gives the same answer
# everywhere.
zip_entries() {
  python3 - "$1" <<'PY'
import sys, zipfile
with zipfile.ZipFile(sys.argv[1]) as z:
    for name in z.namelist():
        # `zip -r` run from inside a directory prefixes entries with `./`.
        # Electron-builder's archives do not. Strip it so both forms compare.
        print(name[2:] if name.startswith('./') else name)
PY
}

# The server binary's path inside the archive.
#
# Both placements end in `server/<name>`, with at most one directory in front of
# it (the macOS `mac-arm64/` / `mac/` wrapper). Requiring a file name after the
# slash matters: a bare `server/` directory entry is not a shipped binary.

for pkg in "$@"; do
  [ -f "$pkg" ] || die "no such package: $pkg"
  [ "$(head -c 2 "$pkg")" = "PK" ] || die "$pkg is not a zip archive"

  # Strip CR: on Windows the python above is a native build, so `print()` emits
  # CRLF and every line ends with `\r`. The line-boundary patterns below then
  # never match (`($|$'\n')` sees `\r`), which is how v0.154.2's Windows
  # package was rejected as "has no desktop executable" while macOS passed —
  # same code, different newline.
  entries=$(zip_entries "$pkg" | tr -d '\r')

  # `printf | grep -q` under `set -o pipefail`: grep exits on first match, printf
  # then hits SIGPIPE and the pipeline reports failure even when the entry IS
  # there. v0.154.0's macOS integrated package was rejected this way (the server
  # was in the zip, `printf: write error: Broken pipe` in the log). Match in bash
  # so no pipeline can decide the verdict.
  #
  # `$entries` is one blob of newline-separated names, so every pattern has to
  # anchor on line boundaries (`(^|$'\n')` … `($|$'\n')`). A bare `^…$` anchors
  # to the whole blob and therefore only matches an archive with exactly one
  # entry — v0.154.1 shipped that mistake and Windows, whose package has
  # hundreds of entries, failed with "has no desktop executable".

  if [ "$mode" = "executable" ]; then
    if ! [[ $entries =~ (^|$'\n')clawbench-desktop(\.exe)?($|$'\n') ]]; then
      # Name the first entry so a future failure shows whether the archive is
      # empty, wrapped in a directory, or genuinely missing the executable.
      die "$(basename "$pkg") has no desktop executable at the archive root (first entry: ${entries%%$'\n'*})"
    fi
    # Payload artifacts were removed from the product; one reappearing means an
    # old build step is still wired in somewhere.
    if [[ $entries == *payload* ]]; then
      die "$(basename "$pkg") contains payload artifacts"
    fi
  elif [ "$mode" = "thin" ]; then
    if [[ $entries =~ (^|$'\n')(.*/)?server/[^/]+($|$'\n') ]]; then
      die "$(basename "$pkg") carries a server binary — a thin package must not embed one"
    fi
  else
    if [[ $entries =~ (^|$'\n')resources/server/ ]]; then
      die "$(basename "$pkg") put the server under resources/ — the app will not find it there"
    fi
    if ! [[ $entries =~ (^|$'\n')([^/$'\n']+/)?server/[^/$'\n']+($|$'\n') ]]; then
      die "$(basename "$pkg") has no server binary at server/<name> or <arch>/server/<name>"
    fi
  fi
  echo "verify-desktop-package: $(basename "$pkg") OK ($mode)"
done
