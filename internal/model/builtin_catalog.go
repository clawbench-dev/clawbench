package model

import (
	_ "embed"
	"encoding/json"
	"sync"
)

// builtin_catalog.json is a models.dev snapshot captured at release build time
// (internal/cmd/genmodelcatalog). It is the fallback when the data dir has no
// snapshot — a fresh install in a network that cannot reach models.dev — so the
// built-in agent still knows which models accept images. The file is committed;
// the release workflow overwrites it before each go build.
//
//go:embed builtin_catalog.json
var builtinCatalogJSON []byte

var (
	builtinCatalogOnce sync.Once
	builtinCatalog     *Catalog
)

// BuiltinCatalog returns the snapshot compiled into the binary, or nil when the
// embedded file is absent or unreadable.
func BuiltinCatalog() *Catalog {
	builtinCatalogOnce.Do(func() {
		var cat Catalog
		if err := json.Unmarshal(builtinCatalogJSON, &cat); err != nil {
			return
		}
		if len(cat.Providers) == 0 {
			return
		}
		builtinCatalog = &cat
	})
	return builtinCatalog
}
