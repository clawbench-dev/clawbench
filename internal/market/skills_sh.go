package market

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// skillsShAdapter reads skills.sh, the mainstream skill directory.
//
// Its JSON API (/api/v1/skills) requires a Vercel OIDC token and answers 401
// anonymously, so the adapter reads the SERVER-RENDERED website instead:
//
//	https://www.skills.sh/            one <a href="/owner/repo/skill"> row each
//	https://www.skills.sh/trending   another ordering, same rows
//	https://www.skills.sh/hot
//	https://www.skills.sh/o/r/skill  meta description, JSON-LD count, the
//	                                 "npx skills add <repo> --skill <name>" line
//
// Install does not fetch anything per file: it clones the repository the page
// names and picks the SKILL.md whose directory (or frontmatter name) matches.
//
// Search uses the site's own UI endpoint, GET /api/search?q=... (no auth). It
// covers the whole index (thousands of skills, with install counts), unlike
// filtering the homepage, which only ever sees the first ~200 rows. /api/v1/*
// stays off-limits: it answers 401 without a Vercel OIDC token.
//
// The API path stays available when a source carries a token (a private
// deployment), but the default built-in source never needs one.
type skillsShAdapter struct{}

// skillsShPageLimit bounds how many rows one HTML page yields.
const skillsShMaxRows = 200

var skillsShItemPath = regexp.MustCompile(`^/[^/]+/[^/]+/[^/]+/?$`)

func (skillsShAdapter) List(src Source, q Cursor, limit int) (ListResult, error) {
	needle := strings.ToLower(strings.TrimSpace(q.Query))
	if needle != "" {
		return listSkillsShSearch(src, needle, limit)
	}
	pagePath := "/"
	if q.After != "" {
		// The adapter's cursor is the page path itself ("/", "/trending",
		// "/hot"), so the caller can page between the site's orderings.
		pagePath = q.After
	}
	body, err := getBytes(src, joinURL(src.URL, pagePath), maxListBytes)
	if err != nil {
		return ListResult{}, err
	}
	rows, err := parseSkillsShIndex(body)
	if err != nil {
		return ListResult{}, newErr(ErrSource, src.ID, "could not parse the skills.sh page: %v", err)
	}
	out := ListResult{Items: []Item{}}
	for _, r := range rows {
		out.Items = append(out.Items, Item{
			SourceID:    src.ID,
			ID:          r.ID,
			Name:        r.Name,
			Publisher:   r.Publisher,
			InstallName: r.Name,
		})
		if limit > 0 && len(out.Items) >= limit {
			break
		}
	}
	return out, nil
}

// skillsShSearchResp is the shape of GET /api/search: the site's own search
// (Algolia-backed) returns a flat skills list, already ordered by relevance.
type skillsShSearchResp struct {
	Skills []skillsShSearchSkill `json:"skills"`
}

type skillsShSearchSkill struct {
	ID       string `json:"id"`
	Source   string `json:"source"`
	Name     string `json:"name"`
	Installs int64  `json:"installs"`
}

// listSkillsShSearch asks the site for matches instead of filtering a page.
// A result id that is not owner/repo/skill is dropped: it would only fail
// later, when the detail or install path validates the same shape.
func listSkillsShSearch(src Source, needle string, limit int) (ListResult, error) {
	params := map[string]string{"q": needle}
	if limit > 0 {
		params["limit"] = strconv.Itoa(limit)
	}
	u, err := withQuery(joinURL(src.URL, "/api/search"), params)
	if err != nil {
		return ListResult{}, newErr(ErrSource, src.ID, "bad url: %v", err)
	}
	body, err := getBytes(src, u, maxListBytes)
	if err != nil {
		return ListResult{}, err
	}
	var parsed skillsShSearchResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return ListResult{}, newErr(ErrSource, src.ID, "the skills.sh search returned invalid JSON: %v", err)
	}
	out := ListResult{Items: make([]Item, 0, len(parsed.Skills))}
	for _, s := range parsed.Skills {
		if len(splitItemID(s.ID)) != 3 {
			continue
		}
		out.Items = append(out.Items, Item{
			SourceID:    src.ID,
			ID:          s.ID,
			Name:        s.Name,
			Publisher:   s.Source,
			Installs:    s.Installs,
			InstallName: s.Name,
		})
	}
	return out, nil
}

// skillsShRow is one directory row from the index page.
type skillsShRow struct {
	ID        string // owner/repo/skill
	Name      string
	Publisher string // owner/repo
}

// parseSkillsShIndex walks the HTML and collects every row anchor: an <a> whose
// href is "/owner/repo/skill", taking the <h3> as the name and the <p> as
// owner/repo. Anything else on the page is ignored.
func parseSkillsShIndex(body []byte) ([]skillsShRow, error) {
	doc, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	var rows []skillsShRow
	seen := map[string]bool{}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			if href := attrValue(n, "href"); skillsShItemPath.MatchString(href) {
				row := rowFromAnchor(n, strings.Trim(href, "/"))
				if row.ID != "" && !seen[row.ID] {
					seen[row.ID] = true
					rows = append(rows, row)
				}
			}
		}
		for c := n.FirstChild; c != nil && len(rows) < skillsShMaxRows; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if len(rows) == 0 {
		return nil, errNoRows
	}
	return rows, nil
}

var errNoRows = &Error{Kind: ErrSource, Msg: "the page lists no skills (its markup may have changed)"}

func rowFromAnchor(a *html.Node, id string) skillsShRow {
	row := skillsShRow{ID: id}
	row.Name = lastSegment(id)
	parts := strings.Split(id, "/")
	if len(parts) == 3 {
		row.Publisher = parts[0] + "/" + parts[1]
	}
	var walk func(n *html.Node, depth int)
	walk = func(n *html.Node, depth int) {
		if depth > 6 {
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode {
				switch c.Data {
				case "h3":
					if t := strings.TrimSpace(textOf(c)); t != "" {
						row.Name = t
					}
				case "p":
					if t := strings.TrimSpace(textOf(c)); t != "" && strings.Count(t, "/") == 1 {
						row.Publisher = t
					}
				}
			}
			walk(c, depth+1)
		}
	}
	walk(a, 0)
	return row
}

// skillsShPage is what the detail page tells us.
type skillsShPage struct {
	Description string
	Installs    int64
	RepoURL     string // https://github.com/owner/repo
	Skill       string
}

func (skillsShAdapter) Detail(src Source, id string) (*Detail, error) {
	page, err := fetchSkillsShPage(src, id)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(id, "/")
	it := Item{
		SourceID: src.ID, ID: id, Name: page.Skill, InstallName: page.Skill,
		Description: page.Description, Installs: page.Installs,
	}
	if len(parts) == 3 {
		it.Publisher = parts[0] + "/" + parts[1]
	}
	installDir := ""
	if len(parts) == 3 {
		installDir = skillMarketDir(src.ID, parts[0], parts[1], parts[2])
	}
	return &Detail{Item: it, Skill: &SkillDetail{
		Files:      0,
		Preview:    page.Description,
		InstallDir: installDir,
	}}, nil
}

// fetchSkillsShPage loads and parses one skill page.
func fetchSkillsShPage(src Source, id string) (skillsShPage, error) {
	parts := strings.Split(id, "/")
	if len(parts) != 3 {
		return skillsShPage{}, newErr(ErrSource, src.ID, "skill id %q must be owner/repo/skill", id)
	}
	body, err := getBytes(src, joinURL(src.URL, "/"+escapePathSegments(id)), maxDetailBytes)
	if err != nil {
		return skillsShPage{}, err
	}
	page, err := parseSkillsShDetail(body)
	if err != nil {
		return skillsShPage{}, newErr(ErrSource, src.ID, "could not parse the skill page %q: %v", id, err)
	}
	if page.Skill == "" {
		page.Skill = parts[2]
	}
	if page.RepoURL == "" {
		page.RepoURL = "https://github.com/" + parts[0] + "/" + parts[1]
	}
	return page, nil
}

var (
	skillsShAddCmd = regexp.MustCompile(`npx skills add (\S+)(?: --skill (\S+))?`)
	jsonLDCount    = regexp.MustCompile(`"userInteractionCount"\s*:\s*"?(\d+)`)
)

// parseSkillsShDetail pulls the description, install count and install command
// out of a rendered skill page.
func parseSkillsShDetail(body []byte) (skillsShPage, error) {
	var page skillsShPage
	doc, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return page, err
	}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "meta" {
			if strings.Contains(strings.ToLower(attrValue(n, "name")), "description") {
				if page.Description == "" {
					page.Description = html.UnescapeString(attrValue(n, "content"))
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	text := string(body)
	if m := jsonLDCount.FindStringSubmatch(text); m != nil {
		page.Installs, _ = strconv.ParseInt(m[1], 10, 64)
	}
	for _, m := range skillsShAddCmd.FindAllStringSubmatch(text, -1) {
		// The rendered snippet closes with markup (<code>…</code><svg …>), so
		// take the first token of each capture, not the whole match.
		repo := firstToken(m[1])
		if strings.HasPrefix(repo, "<") || strings.Contains(repo, "&") || !looksLikeRepo(repo) {
			continue // the usage line "npx skills add <package>"
		}
		page.RepoURL = repo
		page.Skill = firstToken(m[2])
		break
	}
	return page, nil
}

// skillsShInstall downloads nothing: it returns where to clone from and which
// skill directory to pick.
type skillsShInstall struct {
	RepoURL string
	Skill   string
}

func (skillsShAdapter) ResolveInstall(src Source, id string) (skillsShInstall, error) {
	page, err := fetchSkillsShPage(src, id)
	if err != nil {
		return skillsShInstall{}, err
	}
	return skillsShInstall{RepoURL: page.RepoURL, Skill: page.Skill}, nil
}

// firstToken returns s up to the first character that cannot appear in a repo
// URL or a skill name (markup, quotes, angle brackets).
func firstToken(s string) string {
	for i, r := range s {
		if r == '<' || r == '"' || r == '\'' || r == '`' || r == ')' {
			return s[:i]
		}
	}
	return s
}

// looksLikeRepo accepts an https URL or an scp-style git remote.
func looksLikeRepo(s string) bool {
	if strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "git@") {
		return true
	}
	return false
}

// repoCheckoutURL normalises a repository reference to something git can clone.
func repoCheckoutURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" {
		return raw
	}
	return raw
}

// lastSegment returns the text after the final "/" (or the whole string).
func lastSegment(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}
