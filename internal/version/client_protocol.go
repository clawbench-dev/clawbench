package version

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"
)

// clientProtocolFile is the ONE source of truth for the shell<->server
// compatibility number. Every side reads this same file at build time:
//
//   - Go embeds it here and reports it from /api/health and /api/desktop/latest;
//   - the Android build bakes it into BuildConfig.CLIENT_PROTOCOL;
//   - the desktop shell mirrors it in desktop/src/shared/protocol.ts, with a
//     parity test that fails if the two drift.
//
// Bump it ONLY for a breaking change to the contract a shell depends on — the
// native bridge surface, the startup/upgrade endpoints, or the login page
// handshake. The web UI and the WebSocket event schema are NOT part of it: they
// are served by the server and are therefore always the same version as the
// server.
//
// The gates compare this number instead of version strings, so a shell built
// for an older release keeps working against a newer server as long as the
// contract did not change.
//
//go:embed client_protocol.txt
var clientProtocolFile string

// ClientProtocol is the parsed value of client_protocol.txt.
//
// A malformed file is a build-time mistake, so it panics instead of quietly
// reporting 0 — a 0 would make every client look "unknown" and silently fall
// back to the strict version comparison, which is exactly the behavior this
// number exists to replace.
var ClientProtocol = parseClientProtocol(clientProtocolFile)

func parseClientProtocol(raw string) int {
	trimmed := strings.TrimSpace(raw)
	n, err := strconv.Atoi(trimmed)
	if err != nil || n <= 0 {
		panic(fmt.Sprintf("internal/version/client_protocol.txt must contain a positive integer, got %q", raw))
	}
	return n
}
