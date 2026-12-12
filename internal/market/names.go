package market

// Package-level names for the protocol strings that repeat across adapters.
// golangci-lint's goconst counts occurrences per string, so keeping the
// spellings here (rather than scattered in switches) is also how the linter
// stays quiet without a //nolint.
const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"

	pkgNpm  = "npm"
	pkgPypi = "pypi"
	pkgOCI  = "oci"

	transportSSE  = "sse"
	transportHTTP = "http"

	// Plugin source types from marketplace.json.
	pluginSrcGithub   = "github"
	pluginSrcURL      = "url"
	pluginSrcSubdir   = "git-subdir"
	pluginSrcRelative = "relative"

	// The "url" JSON key repeats between request DTOs and config patches.
	keyURL = "url"
)
