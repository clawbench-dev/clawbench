#!/usr/bin/env bash
#
# Reuse a previously published client artifact instead of rebuilding it.
#
# The APK and the desktop shells are thin wrappers around the web UI, so a
# release that changed neither can ship the previous release's binaries. The
# release workflow decides that in scripts/lib/client-guard.mjs; this script
# only fetches what it decided to reuse, and verifies the download is really a
# binary (a proxy error page saved as .apk/.zip would otherwise be embedded in
# every server binary and only fail when a user tries to install it).
#
# Usage:
#   reuse-client-artifact.sh apk <source_tag> <dest_apk>
#   reuse-client-artifact.sh desktop <asset_base> <source_tag> <dest_zip>
#
# Exits non-zero on any failure so the caller can fall back to building.
set -euo pipefail

die() { echo "reuse-client-artifact: $*" >&2; exit 1; }

need() { command -v "$1" >/dev/null 2>&1 || die "missing required tool: $1"; }

# "Is this really a thin package?" lives in ONE place: the same checker the
# release workflow runs before publishing. Duplicating the rule here is what let
# the reuse step keep accepting packages the workflow would have rejected.
here=$(cd "$(dirname "$0")" && pwd)
verify="$here/verify-desktop-package.sh"
[ -f "$verify" ] || die "missing $verify"

is_thin_package() {
  "$verify" thin "$1" >/dev/null 2>&1
}

cmd="${1:-}"
[ -n "$cmd" ] || die "missing subcommand (apk|desktop)"
shift

case "$cmd" in
  apk)
    [ $# -eq 2 ] || die "usage: apk <source_tag> <dest_apk>"
    source_tag="$1"; dest="$2"
    need gh
    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT

    gh release download "$source_tag" --pattern 'clawbench-android-*.apk' --dir "$tmp" \
      || die "no APK asset on release $source_tag"

    src=$(find "$tmp" -name '*.apk' -type f | head -1)
    [ -n "$src" ] || die "downloaded archive contained no .apk"

    # An APK is a zip; "PK" is the magic. A captive portal / proxy error page
    # would be saved as HTML and only fail at install time.
    [ "$(head -c 2 "$src")" = "PK" ] || die "$src is not a zip archive (corrupt download)"

    mkdir -p "$(dirname "$dest")"
    cp "$src" "$dest"
    echo "reused APK from $source_tag -> $dest"
    ;;

  desktop)
    [ $# -eq 3 ] || die "usage: desktop <asset_base> <source_tag> <dest_zip>"
    asset_base="$1"; source_tag="$2"; dest_zip="$3"
    need gh
    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT

    # Download every zip whose name starts with `<asset_base>-` and let the
    # CONTENT decide. Two packages qualify in principle — the thin
    # `<base>-<tag>.zip` and the integrated `<base>-local-<tag>.zip` — and this
    # used to be resolved by pattern-matching the filename. That check is what
    # repeatedly failed: the first version of this script used `<base>-*.zip`,
    # which matched the integrated package too and shipped it as the thin one
    # (v0.152.0: Windows x64 and Linux x64). Tightening the pattern fixed that
    # release but not the next one, because the bad package was already
    # published — reuse then faithfully carried the dirty zip forward
    # (v0.153.0 shipped it again, verbatim).
    #
    # So: no filename rules. Fetch them all, keep the ones that are a real thin
    # package, and refuse when that is not exactly one.
    gh release download "$source_tag" --pattern "${asset_base}-*.zip" --dir "$tmp" \
      || die "no desktop package on release $source_tag"
    set -- "$tmp"/*.zip
    [ -e "$1" ] || die "downloaded no .zip for $asset_base on $source_tag"

    clean=""
    for candidate in "$@"; do
      # "PK" is the magic: a proxy error page saved as .zip would otherwise be
      # reused and only fail for the user unpacking it.
      [ "$(head -c 2 "$candidate")" = "PK" ] \
        || die "$(basename "$candidate") is not a zip archive (corrupt download)"
      # The one property that actually distinguishes the two packages: the
      # integrated one carries the server, the thin one must not. Judged on the
      # file's contents, never its name, so an integrated package published
      # under the thin name is rejected too — that is the exact failure that got
      # shipped twice.
      if ! is_thin_package "$candidate"; then
        echo "reuse-client-artifact: $(basename "$candidate") is not a thin package (carries a server)" >&2
        continue
      fi
      clean="${clean:+$clean
}$candidate"
    done

    [ -n "$clean" ] || die "no thin package for $asset_base on $source_tag: every candidate carries server/"
    count=$(printf '%s\n' "$clean" | wc -l | tr -d ' ')
    [ "$count" = "1" ] \
      || die "expected exactly one thin package for $asset_base on $source_tag, got $count"

    mkdir -p "$(dirname "$dest_zip")"
    cp "$clean" "$dest_zip"
    echo "reused desktop package from $source_tag -> $dest_zip (verified: no server/)"

    ;;

  *)
    die "unknown subcommand: $cmd"
    ;;
esac
