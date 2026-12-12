package market

import (
	"strconv"
	"sync"
	"time"
)

// allSourcesLabel is the "aggregate" source value in GET /api/markets/{kind}/items.
const allSourcesLabel = "all"

// listCache caches each source's first page for a short window. The UI reopens
// the sheet often; hitting the registry every time is both slow and rude. 45s
// is short enough that "install this new thing" feels live.
const (
	listCacheTTL    = 45 * time.Second
	maxListCacheKey = 6 // per kind, bounded
)

type cacheEntry struct {
	at     time.Time
	result ListResult
}

var (
	listCacheMu sync.Mutex
	listCache   = map[string]cacheEntry{}
)

func cacheKey(src Source, q Cursor, limit int) string {
	return src.ID + "\x00" + src.Type + "\x00" + src.URL + "\x00" + q.Query + "\x00" + q.After + "\x00" + strconv.Itoa(limit)
}

func cacheGet(key string) (ListResult, bool) {
	listCacheMu.Lock()
	defer listCacheMu.Unlock()
	e, ok := listCache[key]
	if !ok || time.Since(e.at) > listCacheTTL {
		return ListResult{}, false
	}
	return e.result, true
}

func cachePut(key string, r ListResult) {
	listCacheMu.Lock()
	defer listCacheMu.Unlock()
	if len(listCache) >= maxListCacheKey*4 {
		listCache = map[string]cacheEntry{}
	}
	listCache[key] = cacheEntry{at: time.Now(), result: r}
}

// List returns one page for a single source.
//
// sourceID "all" merges every enabled source of kind. A per-source failure is
// reported only when the aggregate has nothing to show: one broken custom
// source must not hide the official results, but a user who selected "all"
// and sees an empty list needs to know why.
func List(kind, sourceID string, q Cursor, limit int) (ListResult, error) {
	if !ValidKind(kind) {
		return ListResult{}, newErr(ErrConfig, "", "unknown market kind %q", kind)
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	if sourceID == "" || sourceID == allSourcesLabel {
		return listAll(kind, q, limit)
	}
	src, ok := FindSource(kind, sourceID)
	if !ok {
		return ListResult{}, &Error{Kind: ErrNotFound, Msg: "source " + sourceID + " not found"}
	}
	if !src.Enabled {
		return ListResult{}, newErr(ErrConfig, src.ID, "this source is disabled")
	}
	ad, err := adapterFor(src)
	if err != nil {
		return ListResult{}, err
	}
	key := cacheKey(src, q, limit)
	if r, ok := cacheGet(key); ok {
		return r, nil
	}
	r, err := ad.List(src, q, limit)
	if err != nil {
		return ListResult{}, err
	}
	cachePut(key, r)
	return r, nil
}

// listAll merges every enabled source. The aggregate page is a single page per
// source: continuation cursors are only meaningful per source, so "all" never
// paginates (each source's first page is already the popular top).
func listAll(kind string, q Cursor, limit int) (ListResult, error) {
	sources := EnabledSources(kind)
	if len(sources) == 0 {
		return ListResult{Items: []Item{}}, nil
	}
	type res struct {
		idx int
		r   ListResult
		err error
	}
	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		all []res
	)
	// Sources are fetched in parallel: a slow custom source must not delay the
	// official one.
	for i, src := range sources {
		wg.Add(1)
		go func(i int, src Source) {
			defer wg.Done()
			ad, err := adapterFor(src)
			if err != nil {
				mu.Lock()
				all = append(all, res{idx: i, err: err})
				mu.Unlock()
				return
			}
			r, err := ad.List(src, Cursor{Query: q.Query}, limit)
			mu.Lock()
			all = append(all, res{idx: i, r: r, err: err})
			mu.Unlock()
		}(i, src)
	}
	wg.Wait()

	// Keep source order stable regardless of completion order.
	byIdx := make([]res, len(sources))
	for _, r := range all {
		byIdx[r.idx] = r
	}
	out := ListResult{Items: []Item{}}
	var firstErr error
	for _, r := range byIdx {
		if r.err != nil {
			if firstErr == nil {
				firstErr = r.err
			}
			continue
		}
		out.Items = append(out.Items, r.r.Items...)
	}
	if len(out.Items) == 0 && firstErr != nil {
		return ListResult{}, firstErr
	}
	return out, nil
}

// GetDetail fetches one item's detail from its source.
func GetDetail(kind, sourceID, id string) (*Detail, error) {
	if !ValidKind(kind) {
		return nil, newErr(ErrConfig, "", "unknown market kind %q", kind)
	}
	if id == "" {
		return nil, newErr(ErrConfig, "", "id is required")
	}
	src, ok := FindSource(kind, sourceID)
	if !ok {
		return nil, &Error{Kind: ErrNotFound, Msg: "source " + sourceID + " not found"}
	}
	ad, err := adapterFor(src)
	if err != nil {
		return nil, err
	}
	d, err := ad.Detail(src, id)
	if err != nil {
		return nil, err
	}
	// Only the field for the requested kind is present.
	switch kind {
	case KindMCP:
		d.Skill, d.App = nil, nil
		if d.MCP != nil {
			d.MCP.SuggestedName = suggestedNameFor(kind, d.MCP.SuggestedName)
		}
	case KindSkills:
		d.MCP, d.App = nil, nil
	case KindApps:
		d.MCP, d.Skill = nil, nil
	}
	d.SourceID = src.ID
	return d, nil
}

// Install dispatches by kind. MCP and skills are fully handled here; apps are
// downloaded and verified here, but the staging/commit (which needs the app
// host) is done by the caller through InstallApp.
func Install(kind string, req InstallRequest) (*InstallResult, error) {
	switch kind {
	case KindMCP:
		return InstallMCP(req)
	case KindSkills:
		return InstallSkill(req)
	case KindApps:
		return nil, newErr(ErrConfig, "", "apps are installed through InstallApp")
	default:
		return nil, newErr(ErrConfig, "", "unknown market kind %q", kind)
	}
}

// suggestedNameFor normalises a suggested install name per kind.
func suggestedNameFor(kind, name string) string {
	if kind == KindMCP {
		return SanitizeMCPServerName(name)
	}
	return name
}
