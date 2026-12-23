package indexer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/text/encoding/htmlindex"

	"github.com/usersaynoso/marrow/internal/logx"
	"github.com/usersaynoso/marrow/internal/netguard"
)

type cardigann struct {
	cfg  Config
	def  *Definition
	base string
	http *http.Client
	jar  *cookiejar.Jar
	ua   string

	mu       sync.Mutex
	loggedIn bool
	lastReq  time.Time
}

const defaultUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

func newCardigann(c Config) (*cardigann, error) {
	def, err := ParseDefinition(c.DefinitionYAML)
	if err != nil {
		return nil, err
	}
	base := strings.TrimSpace(c.URL)
	if base == "" {
		base = def.Links[0]
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("the site address must be a full http:// or https:// URL")
	}
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	jar, _ := cookiejar.New(nil)
	cg := &cardigann{cfg: c, def: def, base: base, jar: jar, ua: defaultUA}
	if c.HTTP != nil {
		cl := *c.HTTP
		cl.Jar = jar
		cg.http = &cl
	} else {
		cl := netguard.Client(netguard.LAN, 60*time.Second)
		cl.Jar = jar
		cg.http = cl
	}
	for _, s := range def.UserSettings() {
		if s.Type == "password" && c.Settings[s.Name] != "" {
			logx.RegisterSecret(c.Settings[s.Name])
		}
	}
	return cg, nil
}

func (c *cardigann) Protocol() string { return Torrent }

// config is the .Config template scope: defaults overlaid with the user's
// values. Unticked checkboxes are "" so `{{ if .Config.x }}` reads as false.
func (c *cardigann) config() map[string]string {
	out := map[string]string{"sitelink": c.base}
	for _, s := range c.def.UserSettings() {
		v, set := c.cfg.Settings[s.Name]
		if !set {
			v = s.Default
		}
		if s.Type == "checkbox" && (v == "false" || v == "0") {
			v = ""
		}
		out[s.Name] = v
	}
	for k, v := range c.cfg.Settings {
		if _, ok := out[k]; !ok {
			out[k] = v
		}
	}
	return out
}

func (c *cardigann) scope(q Query, keywords string) map[string]any {
	qm := map[string]string{"Q": q.Text, "Keywords": keywords, "Series": "", "Movie": "", "Season": "", "Ep": "", "Year": "", "IMDBID": q.IMDBID, "IMDBIDShort": strings.TrimPrefix(q.IMDBID, "tt"), "TMDBID": "", "TVDBID": "", "Limit": "", "Offset": "", "Album": "", "Artist": "", "Author": "", "Title": "", "Type": "search"}
	if q.MediaType == "tv" {
		qm["Series"], qm["Type"] = q.Text, "tvsearch"
	} else if q.MediaType == "movie" {
		qm["Movie"], qm["Type"] = q.Text, "movie"
	}
	if q.Season != nil {
		qm["Season"] = strconv.Itoa(*q.Season)
	}
	if q.Episode != nil {
		qm["Ep"] = strconv.Itoa(*q.Episode)
	}
	if q.Year > 0 {
		qm["Year"] = strconv.Itoa(q.Year)
	}
	if q.TMDBID > 0 {
		qm["TMDBID"] = strconv.FormatInt(q.TMDBID, 10)
	}
	if q.TVDBID > 0 {
		qm["TVDBID"] = strconv.FormatInt(q.TVDBID, 10)
	}
	now := time.Now()
	return map[string]any{
		"Config": c.config(), "Query": qm, "Keywords": keywords, "Categories": c.siteCategories(q.MediaType),
		"Result": map[string]string{}, "True": "True", "False": "",
		"Today": map[string]string{"Year": strconv.Itoa(now.Year()), "Month": strconv.Itoa(int(now.Month())), "Day": strconv.Itoa(now.Day())},
	}
}

// newznabCat maps a Cardigann category name ("Movies/HD", "TV") to a number.
func newznabCat(name string) int {
	n := strings.ToLower(name)
	switch {
	case strings.HasPrefix(n, "movies"):
		return CatMovies
	case strings.HasPrefix(n, "tv"):
		return CatTV
	case strings.HasPrefix(n, "audio"):
		return 3000
	case strings.HasPrefix(n, "pc"):
		return 4000
	case strings.HasPrefix(n, "xxx"):
		return 6000
	case strings.HasPrefix(n, "books"):
		return 7000
	}
	return 8000
}

// siteCategories lists the tracker's own category ids for a media type.
func (c *cardigann) siteCategories(mediaType string) []string {
	want := 0
	switch mediaType {
	case "movie":
		want = CatMovies
	case "tv":
		want = CatTV
	}
	var out []string
	for _, m := range c.def.Caps.CategoryMappings {
		nz := newznabCat(m.Cat)
		if want == 0 && (nz == CatMovies || nz == CatTV) || nz == want {
			out = append(out, m.ID)
		}
	}
	for id, cat := range c.def.Caps.Categories {
		nz := newznabCat(cat)
		if want == 0 && (nz == CatMovies || nz == CatTV) || nz == want {
			out = append(out, id)
		}
	}
	if out == nil {
		out = []string{}
	}
	return out
}

func (c *cardigann) catFor(siteID string) int {
	for _, m := range c.def.Caps.CategoryMappings {
		if m.ID == siteID || strings.EqualFold(m.Desc, siteID) {
			return newznabCat(m.Cat)
		}
	}
	if cat, ok := c.def.Caps.Categories[siteID]; ok {
		return newznabCat(cat)
	}
	return 0
}

func (c *cardigann) resolve(ref string) string {
	if strings.HasPrefix(ref, "magnet:") {
		return ref
	}
	b, err := url.Parse(c.base)
	if err != nil {
		return ref
	}
	u, err := url.Parse(strings.TrimSpace(ref))
	if err != nil {
		return ref
	}
	return b.ResolveReference(u).String()
}

// do sends one request with the session, pacing requests when the
// definition asks, and routes around anti-bot pages through FlareSolverr.
func (c *cardigann) do(ctx context.Context, method, target string, form url.Values, hdr map[string]stringList, scope map[string]any) ([]byte, *url.URL, error) {
	if d := c.def.RequestDelay; d > 0 {
		c.mu.Lock()
		wait := time.Until(c.lastReq.Add(time.Duration(d * float64(time.Second))))
		c.lastReq = time.Now().Add(max(wait, 0))
		c.mu.Unlock()
		if wait > 0 {
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(wait):
			}
		}
	}
	var body io.Reader
	if method == http.MethodPost {
		body = strings.NewReader(form.Encode())
	} else if len(form) > 0 {
		sep := "?"
		if strings.Contains(target, "?") {
			sep = "&"
		}
		target += sep + form.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("Accept-Language", "en-GB,en;q=0.8")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, vals := range hdr {
		for _, v := range vals {
			if r, err := render(v, scope); err == nil {
				req.Header.Set(k, r)
			}
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, errors.New(logx.Redact(err.Error()))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if looksLikeChallenge(resp.StatusCode, raw) {
		if c.cfg.FlareSolverrURL == "" {
			return nil, nil, ErrChallenge
		}
		solved, err := c.solve(ctx, method, target, form)
		if err != nil {
			return nil, nil, err
		}
		return c.decode(solved), resp.Request.URL, nil
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, nil, &RateLimited{RetryAfter: retryAfter(resp)}
	}
	if resp.StatusCode >= 400 {
		return nil, nil, fmt.Errorf("the site answered %d", resp.StatusCode)
	}
	return c.decode(raw), resp.Request.URL, nil
}

// decode converts the site's declared encoding to UTF-8.
func (c *cardigann) decode(b []byte) []byte {
	enc := strings.TrimSpace(c.def.Encoding)
	if enc == "" || strings.EqualFold(enc, "utf-8") || strings.EqualFold(enc, "utf8") {
		return b
	}
	e, err := htmlindex.Get(enc)
	if err != nil {
		return b
	}
	out, err := e.NewDecoder().Bytes(b)
	if err != nil {
		return b
	}
	return out
}

// solve asks FlareSolverr (or Byparr, which speaks the same API) to fetch a
// page through a real browser, then adopts its cookies and user agent.
func (c *cardigann) solve(ctx context.Context, method, target string, form url.Values) ([]byte, error) {
	payload := map[string]any{"cmd": "request.get", "url": target, "maxTimeout": 60000}
	if method == http.MethodPost {
		payload["cmd"], payload["postData"] = "request.post", form.Encode()
	}
	b, _ := json.Marshal(payload)
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.cfg.FlareSolverrURL, "/")+"/v1", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := netguard.Client(netguard.LAN, 95*time.Second).Do(req)
	if err != nil {
		return nil, fmt.Errorf("FlareSolverr is unreachable: %s", logx.Redact(err.Error()))
	}
	defer resp.Body.Close()
	var out struct {
		Status   string `json:"status"`
		Message  string `json:"message"`
		Solution struct {
			URL       string `json:"url"`
			Status    int    `json:"status"`
			Response  string `json:"response"`
			UserAgent string `json:"userAgent"`
			Cookies   []struct {
				Name, Value, Domain, Path string
			} `json:"cookies"`
		} `json:"solution"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&out); err != nil {
		return nil, errors.New("FlareSolverr returned something unexpected")
	}
	if out.Status != "ok" {
		return nil, fmt.Errorf("FlareSolverr could not solve the challenge: %s", out.Message)
	}
	if u, err := url.Parse(target); err == nil {
		var cookies []*http.Cookie
		for _, ck := range out.Solution.Cookies {
			cookies = append(cookies, &http.Cookie{Name: ck.Name, Value: ck.Value, Path: "/"})
		}
		c.jar.SetCookies(u, cookies)
	}
	if out.Solution.UserAgent != "" {
		c.ua = out.Solution.UserAgent
	}
	return []byte(out.Solution.Response), nil
}

// ---- login

func (c *cardigann) login(ctx context.Context) error {
	l := c.def.Login
	if l == nil {
		return nil
	}
	scope := c.scope(Query{}, "")
	cfg := c.config()
	u, _ := url.Parse(c.base)
	inputs := url.Values{}
	for k, v := range l.Inputs {
		r, err := render(v, scope)
		if err != nil {
			return err
		}
		inputs.Set(k, r)
	}
	method := strings.ToLower(l.Method)
	if method == "" {
		method = "form"
		if l.Form == "" && len(l.Inputs) > 0 {
			method = "post"
		}
	}
	var page []byte
	var err error
	switch method {
	case "cookie":
		raw := cfg["cookie"]
		if raw == "" {
			return errors.New("this indexer needs a cookie copied from your browser")
		}
		var cookies []*http.Cookie
		for _, part := range strings.Split(raw, ";") {
			if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok {
				cookies = append(cookies, &http.Cookie{Name: k, Value: v, Path: "/"})
			}
		}
		c.jar.SetCookies(u, cookies)
	case "get":
		page, _, err = c.do(ctx, http.MethodGet, c.resolve(l.Path), inputs, l.Headers, scope)
	case "oneurl":
		one, rerr := render(l.Inputs["oneurl"], scope)
		if rerr != nil {
			return rerr
		}
		page, _, err = c.do(ctx, http.MethodGet, c.resolve(l.Path+one), nil, l.Headers, scope)
	case "post":
		page, _, err = c.do(ctx, http.MethodPost, c.resolve(l.Path), inputs, l.Headers, scope)
	default: // form
		var landing []byte
		var at *url.URL
		landing, at, err = c.do(ctx, http.MethodGet, c.resolve(l.Path), nil, l.Headers, scope)
		if err != nil {
			return fmt.Errorf("could not open the login page: %w", err)
		}
		doc, perr := goquery.NewDocumentFromReader(bytes.NewReader(landing))
		if perr != nil {
			return perr
		}
		sel := l.Form
		if sel == "" {
			sel = "form"
		}
		form := doc.Find(sel).First()
		if form.Length() == 0 {
			return fmt.Errorf("the login form (%s) was not found - the site layout may have changed", sel)
		}
		values := url.Values{}
		form.Find("input, select, textarea").Each(func(_ int, in *goquery.Selection) {
			name, ok := in.Attr("name")
			if !ok || name == "" {
				return
			}
			if t, _ := in.Attr("type"); (t == "checkbox" || t == "radio") && in.AttrOr("checked", "\x00") == "\x00" {
				return
			}
			if t, _ := in.Attr("type"); t == "submit" || t == "image" || t == "button" {
				return
			}
			values.Set(name, in.AttrOr("value", ""))
		})
		for name, sd := range l.SelectorInputs {
			if v, err := c.extractHTML(doc.Selection, sd, scope); err == nil {
				values.Set(name, v)
			}
		}
		for k := range inputs {
			values.Set(k, inputs.Get(k))
		}
		action := l.SubmitPath
		if action == "" {
			action = form.AttrOr("action", "")
		}
		target := at.String()
		if action != "" {
			if a, err := url.Parse(action); err == nil {
				target = at.ResolveReference(a).String()
			}
		}
		if strings.EqualFold(form.AttrOr("method", "post"), "get") {
			page, _, err = c.do(ctx, http.MethodGet, target, values, l.Headers, scope)
		} else {
			page, _, err = c.do(ctx, http.MethodPost, target, values, l.Headers, scope)
		}
	}
	if err != nil {
		return fmt.Errorf("login failed: %w", err)
	}
	if len(page) > 0 && len(l.Error) > 0 {
		if doc, perr := goquery.NewDocumentFromReader(bytes.NewReader(page)); perr == nil {
			for _, e := range l.Error {
				hit := doc.Find(e.Selector)
				if hit.Length() == 0 {
					continue
				}
				msg := strings.TrimSpace(hit.First().Text())
				if e.Message != nil {
					if m, err := c.extractHTML(doc.Selection, *e.Message, scope); err == nil && m != "" {
						msg = m
					}
				}
				return fmt.Errorf("%w: %s", ErrAuth, strings.Join(strings.Fields(msg), " "))
			}
		}
	}
	if l.Test.Path != "" {
		ok, err := c.checkLogin(ctx)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: the site did not accept the login", ErrAuth)
		}
	}
	c.loggedIn = true
	return nil
}

func (c *cardigann) checkLogin(ctx context.Context) (bool, error) {
	l := c.def.Login
	page, at, err := c.do(ctx, http.MethodGet, c.resolve(l.Test.Path), nil, nil, c.scope(Query{}, ""))
	if err != nil {
		return false, err
	}
	if l.Test.Selector == "" {
		// No selector: being bounced to the login page means logged out.
		return !strings.Contains(at.Path, strings.Trim(l.Path, "/")) || l.Path == "", nil
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(page))
	if err != nil {
		return false, err
	}
	return doc.Find(l.Test.Selector).Length() > 0, nil
}

func (c *cardigann) ensureLogin(ctx context.Context) error {
	c.mu.Lock()
	in := c.loggedIn
	c.mu.Unlock()
	if in || c.def.Login == nil {
		return nil
	}
	return c.login(ctx)
}

func (c *cardigann) Test(ctx context.Context) error {
	c.mu.Lock()
	c.loggedIn = false
	c.mu.Unlock()
	if err := c.ensureLogin(ctx); err != nil {
		return err
	}
	_, err := c.Search(ctx, Query{Limit: 5})
	return err
}

// ---- search

func (c *cardigann) keywords(q Query) string {
	k := q.Text
	if q.MediaType == "tv" && q.Season != nil {
		if q.Episode != nil {
			k = fmt.Sprintf("%s S%02dE%02d", k, *q.Season, *q.Episode)
		} else {
			k = fmt.Sprintf("%s S%02d", k, *q.Season)
		}
	} else if q.MediaType == "movie" && q.Year > 0 && k != "" {
		k = fmt.Sprintf("%s %d", k, q.Year)
	}
	return strings.TrimSpace(k)
}

func (c *cardigann) Search(ctx context.Context, q Query) ([]Result, error) {
	if err := c.ensureLogin(ctx); err != nil {
		return nil, err
	}
	results, loggedOut, err := c.search(ctx, q)
	if err == nil && loggedOut && c.def.Login != nil {
		// The session expired: log in again and retry once.
		c.mu.Lock()
		c.loggedIn = false
		c.mu.Unlock()
		if err := c.login(ctx); err != nil {
			return nil, err
		}
		results, _, err = c.search(ctx, q)
	}
	return results, err
}

func (c *cardigann) search(ctx context.Context, q Query) (results []Result, loggedOut bool, err error) {
	s := c.def.Search
	kw, err := applyFilters(c.keywords(q), s.KeywordsFilters, c.scope(q, c.keywords(q)))
	if err != nil {
		return nil, false, err
	}
	scope := c.scope(q, kw)
	paths := s.Paths
	if len(paths) == 0 {
		paths = []searchPath{{Path: s.Path}}
	}
	want := map[string]bool{}
	for _, id := range c.siteCategories(q.MediaType) {
		want[id] = true
	}
	seen := map[string]bool{}
	for _, p := range paths {
		if len(p.Categories) > 0 {
			match := false
			for _, pc := range p.Categories {
				if strings.HasPrefix(pc, "!") {
					continue
				}
				if want[pc] {
					match = true
				}
			}
			if !match {
				continue
			}
		}
		target, err := render(p.Path, scope)
		if err != nil {
			return nil, false, err
		}
		form := url.Values{}
		rawQuery := ""
		add := func(inputs map[string]string) error {
			for k, v := range inputs {
				r, err := render(v, scope)
				if err != nil {
					return err
				}
				if k == "$raw" {
					rawQuery += strings.TrimPrefix(r, "&") + "&"
					continue
				}
				if r == "" && !s.AllowEmpty {
					continue
				}
				form.Set(k, r)
			}
			return nil
		}
		if p.InheritInputs == nil || *p.InheritInputs {
			if err := add(s.Inputs); err != nil {
				return nil, false, err
			}
		}
		if err := add(p.Inputs); err != nil {
			return nil, false, err
		}
		full := c.resolve(target)
		if rawQuery != "" {
			sep := "?"
			if strings.Contains(full, "?") {
				sep = "&"
			}
			full += sep + strings.TrimSuffix(rawQuery, "&")
		}
		method := http.MethodGet
		if strings.EqualFold(p.Method, "post") {
			method = http.MethodPost
		}
		body, at, err := c.do(ctx, method, full, form, s.Headers, scope)
		if err != nil {
			return nil, false, err
		}
		if l := c.def.Login; l != nil && l.Path != "" && at != nil && strings.Contains(at.Path, strings.Trim(l.Path, "/")) && !strings.Contains(full, strings.Trim(l.Path, "/")) {
			return nil, true, nil
		}
		var rows []Result
		if p.Response != nil && strings.EqualFold(p.Response.Type, "json") {
			rows, err = c.parseJSON(body, scope, p.Response.NoResultsMessage)
		} else {
			rows, err = c.parseHTML(body, scope)
		}
		if err != nil {
			return nil, false, err
		}
		for _, r := range rows {
			if !seen[r.GUID] {
				seen[r.GUID] = true
				results = append(results, r)
			}
		}
	}
	if results == nil {
		results = []Result{}
	}
	return results, false, nil
}

// extractHTML reads one value out of a selection per a selector block.
func (c *cardigann) extractHTML(row *goquery.Selection, sd selectorDef, scope map[string]any) (string, error) {
	var val string
	found := true
	switch {
	case sd.Text != nil:
		r, err := render(*sd.Text, scope)
		if err != nil {
			return "", err
		}
		val = r
	case sd.Selector != "" || len(sd.Case) > 0:
		node := row
		if sd.Selector != "" {
			sel, err := render(sd.Selector, scope)
			if err != nil {
				return "", err
			}
			node = row.Find(sel)
			if node.Length() == 0 && row.Is(sel) {
				node = row
			}
			node = node.First()
		}
		if node.Length() == 0 {
			found = false
			break
		}
		if sd.Remove != "" {
			node = node.Clone()
			node.Find(sd.Remove).Remove()
		}
		switch {
		case len(sd.Case) > 0:
			found = false
			for sel, v := range sd.Case {
				if sel == "*" {
					continue
				}
				if node.Is(sel) || node.Find(sel).Length() > 0 {
					val, found = v, true
					break
				}
			}
			if !found {
				if v, ok := sd.Case["*"]; ok {
					val, found = v, true
				}
			}
		case sd.Attribute != "":
			val, found = node.Attr(sd.Attribute)
		default:
			val = node.Text()
		}
	default:
		val = row.Text()
	}
	val = strings.TrimSpace(val)
	if !found || val == "" {
		if sd.Default != nil {
			r, err := render(*sd.Default, scope)
			return r, err
		}
		if !found {
			if sd.Optional {
				return "", nil
			}
			return "", fmt.Errorf("selector %q matched nothing", sd.Selector)
		}
	}
	return applyFilters(val, sd.Filters, scope)
}

func (c *cardigann) parseHTML(body []byte, scope map[string]any) ([]Result, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for _, e := range c.def.Search.Error {
		if hit := doc.Find(e.Selector); hit.Length() > 0 {
			return nil, fmt.Errorf("the site reported: %s", strings.Join(strings.Fields(hit.First().Text()), " "))
		}
	}
	rd := c.def.Search.Rows
	sel, err := render(rd.Selector, scope)
	if err != nil {
		return nil, err
	}
	rows := doc.Find(sel)
	var out []Result
	var firstErr error
	skip := 0
	rows.Each(func(i int, row *goquery.Selection) {
		if skip > 0 {
			skip--
			return
		}
		// "after: N" merges the next N rows into this one (two-line listings).
		if rd.After > 0 {
			merged := row.Clone()
			next := row
			for n := 0; n < rd.After; n++ {
				next = next.Next()
				merged.AppendSelection(next.Children().Clone())
			}
			skip = rd.After
			row = merged
		}
		r, err := c.buildResult(scope, func(sd selectorDef, sc map[string]any) (string, error) { return c.extractHTML(row, sd, sc) })
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			return
		}
		if r != nil {
			out = append(out, *r)
		}
	})
	// A page where every row failed means the definition no longer fits.
	if len(out) == 0 && firstErr != nil && rows.Length() > 0 {
		return nil, fmt.Errorf("could not read the results: %w", firstErr)
	}
	return out, nil
}

// jsonPath walks "a.b.0.c". "$" and "" are the value itself.
func jsonPath(v any, path string) (any, bool) {
	path = strings.TrimPrefix(strings.TrimPrefix(path, "$"), ".")
	if path == "" {
		return v, true
	}
	for _, key := range strings.Split(path, ".") {
		switch t := v.(type) {
		case map[string]any:
			nv, ok := t[key]
			if !ok {
				return nil, false
			}
			v = nv
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(t) {
				return nil, false
			}
			v = t[i]
		default:
			return nil, false
		}
	}
	return v, true
}

func jsonString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		if t {
			return "True"
		}
		return "False"
	case []any:
		parts := make([]string, len(t))
		for i, x := range t {
			parts[i] = jsonString(x)
		}
		return strings.Join(parts, ",")
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func (c *cardigann) parseJSON(body []byte, scope map[string]any, noResults string) ([]Result, error) {
	if noResults != "" && strings.Contains(string(body), noResults) {
		return nil, nil
	}
	var root any
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&root); err != nil {
		return nil, errors.New("the site did not return JSON - it may be showing a login or error page")
	}
	rd := c.def.Search.Rows
	if rd.Count != nil {
		if n, ok := jsonPath(root, rd.Count.Selector); ok && (jsonString(n) == "0" || jsonString(n) == "") {
			return nil, nil
		}
	}
	list, ok := jsonPath(root, rd.Selector)
	if !ok {
		return nil, nil
	}
	arr, isArr := list.([]any)
	if !isArr {
		if m, isMap := list.(map[string]any); isMap { // objects keyed by id
			for _, v := range m {
				arr = append(arr, v)
			}
		} else {
			return nil, nil
		}
	}
	type pair struct{ row, parent any }
	var rows []pair
	for _, item := range arr {
		if rd.Attribute != "" {
			sub, ok := jsonPath(item, rd.Attribute)
			subs, isArr := sub.([]any)
			if !ok || !isArr {
				if rd.MissingAttributeEqualsNoResults {
					continue
				}
				rows = append(rows, pair{item, item})
				continue
			}
			for _, s := range subs {
				rows = append(rows, pair{s, item})
			}
			continue
		}
		rows = append(rows, pair{item, item})
	}
	var out []Result
	var firstErr error
	for _, pr := range rows {
		extract := func(sd selectorDef, sc map[string]any) (string, error) {
			var val string
			found := true
			switch {
			case sd.Text != nil:
				r, err := render(*sd.Text, sc)
				if err != nil {
					return "", err
				}
				val = r
			case sd.Selector != "":
				sel, err := render(sd.Selector, sc)
				if err != nil {
					return "", err
				}
				src := pr.row
				if strings.HasPrefix(sel, "..") { // reach up to the parent item
					src, sel = pr.parent, strings.TrimPrefix(sel, "..")
				}
				var v any
				v, found = jsonPath(src, sel)
				if found {
					val = jsonString(v)
					if arr, isArr := v.([]any); isArr {
						for _, f := range sd.Filters {
							if f.Name == "jsonjoinarray" && len(f.Args) >= 2 {
								var parts []string
								for _, x := range arr {
									if pv, ok := jsonPath(x, f.Args[0]); ok {
										parts = append(parts, jsonString(pv))
									}
								}
								val = strings.Join(parts, f.Args[1])
							}
						}
					}
					if len(sd.Case) > 0 {
						if mapped, ok := sd.Case[val]; ok {
							val = mapped
						} else if def, ok := sd.Case["*"]; ok {
							val = def
						}
					}
				}
			}
			val = strings.TrimSpace(val)
			if !found || val == "" {
				if sd.Default != nil {
					return render(*sd.Default, sc)
				}
				if !found {
					if sd.Optional {
						return "", nil
					}
					return "", fmt.Errorf("field %q is missing from the response", sd.Selector)
				}
			}
			return applyFilters(val, sd.Filters, sc)
		}
		r, err := c.buildResult(scope, extract)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if r != nil {
			out = append(out, *r)
		}
	}
	if len(out) == 0 && firstErr != nil {
		return nil, fmt.Errorf("could not read the results: %w", firstErr)
	}
	return out, nil
}

// buildResult runs every field for one row and maps them onto a Result.
func (c *cardigann) buildResult(scope map[string]any, extract func(selectorDef, map[string]any) (string, error)) (*Result, error) {
	fields := map[string]string{}
	sc := map[string]any{}
	for k, v := range scope {
		sc[k] = v
	}
	sc["Result"] = fields
	for _, f := range c.def.Search.Fields {
		name, _, _ := strings.Cut(f.Name, "|") // "title|append" style modifiers
		v, err := extract(f.Def, sc)
		if err != nil {
			if f.Def.Optional {
				continue
			}
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		fields[name] = v
	}
	r := &Result{IndexerID: c.cfg.ID, Indexer: c.cfg.Name, Priority: c.cfg.Priority, Protocol: Torrent, Title: strings.Join(strings.Fields(fields["title"]), " ")}
	if r.Title == "" {
		return nil, nil
	}
	if d := fields["details"]; d != "" {
		r.InfoURL = c.resolve(d)
	}
	if d := fields["download"]; d != "" {
		r.DownloadURL = c.resolve(d)
	}
	if m := fields["magnet"]; strings.HasPrefix(m, "magnet:") {
		r.MagnetURL = m
	}
	if strings.HasPrefix(r.DownloadURL, "magnet:") {
		r.MagnetURL, r.DownloadURL = r.DownloadURL, ""
	}
	r.InfoHash = strings.ToLower(fields["infohash"])
	if r.MagnetURL == "" && len(r.InfoHash) == 40 {
		r.MagnetURL = "magnet:?xt=urn:btih:" + r.InfoHash + "&dn=" + url.QueryEscape(r.Title)
		// A bare hash relies on DHT alone. Public sites expect well-known
		// open trackers alongside it, which finds peers much sooner.
		if c.def.Type == "public" {
			for _, t := range openTrackers {
				r.MagnetURL += "&tr=" + url.QueryEscape(t)
			}
		}
	}
	if r.DownloadURL == "" && r.MagnetURL == "" {
		if c.def.Download != nil && r.InfoURL != "" {
			r.DownloadURL = r.InfoURL // resolved through the download block
		} else {
			return nil, nil
		}
	}
	r.SizeBytes = parseSize(fields["size"])
	num := func(k string) *int {
		v := strings.ReplaceAll(strings.ReplaceAll(fields[k], ",", ""), ".", "")
		if v == "" {
			return nil
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return nil
		}
		return &n
	}
	r.Seeders, r.Leechers = num("seeders"), num("leechers")
	if g := num("grabs"); g != nil {
		r.Grabs = *g
	}
	if d := fields["date"]; d != "" {
		if t, err := time.Parse(time.RFC3339, d); err == nil {
			r.Published = t
		} else {
			r.Published = fuzzyTime(d, time.Now())
		}
	}
	if cat := fields["category"]; cat != "" {
		if n := c.catFor(cat); n > 0 {
			r.Categories = []int{n}
		}
	} else if cat := fields["categorydesc"]; cat != "" {
		if n := c.catFor(cat); n > 0 {
			r.Categories = []int{n}
		}
	}
	if im := fields["imdbid"] + fields["imdb"]; im != "" {
		if m := reIMDbID.FindString(im); m != "" {
			r.IMDBID = m
		} else if _, err := strconv.Atoi(im); err == nil {
			r.IMDBID = "tt" + fmt.Sprintf("%07s", im)
		}
	}
	if f, err := strconv.ParseFloat(fields["downloadvolumefactor"], 64); err == nil {
		r.DownloadFactor = &f
	}
	r.GUID = r.InfoURL
	if r.GUID == "" {
		r.GUID = r.DownloadURL + r.MagnetURL
	}
	return r, nil
}

// ---- download

func (c *cardigann) Download(ctx context.Context, link string) ([]byte, string, error) {
	if strings.HasPrefix(link, "magnet:") {
		return nil, link, nil
	}
	if err := c.ensureLogin(ctx); err != nil {
		return nil, "", err
	}
	scope := c.scope(Query{}, "")
	d := c.def.Download
	if d != nil {
		if d.Before != nil {
			target := link
			if d.Before.Path != "" {
				p, err := render(d.Before.Path, scope)
				if err != nil {
					return nil, "", err
				}
				target = c.resolve(p)
			}
			form := url.Values{}
			for k, v := range d.Before.Inputs {
				if r, err := render(v, scope); err == nil {
					form.Set(k, r)
				}
			}
			method := http.MethodGet
			if strings.EqualFold(d.Before.Method, "post") {
				method = http.MethodPost
			}
			if _, _, err := c.do(ctx, method, target, form, d.Headers, scope); err != nil {
				return nil, "", err
			}
		}
		if len(d.Selectors) > 0 || d.InfoHash != nil {
			page, at, err := c.do(ctx, http.MethodGet, link, nil, d.Headers, scope)
			if err != nil {
				return nil, "", err
			}
			doc, err := goquery.NewDocumentFromReader(bytes.NewReader(page))
			if err != nil {
				return nil, "", err
			}
			if d.InfoHash != nil {
				if hash, err := c.extractHTML(doc.Selection, d.InfoHash.Hash, scope); err == nil && len(hash) >= 32 {
					title, _ := c.extractHTML(doc.Selection, d.InfoHash.Title, scope)
					return nil, "magnet:?xt=urn:btih:" + strings.ToLower(hash) + "&dn=" + url.QueryEscape(title), nil
				}
			}
			found := ""
			for _, sd := range d.Selectors {
				if v, err := c.extractHTML(doc.Selection, sd, scope); err == nil && v != "" {
					found = v
					break
				}
			}
			if found == "" {
				return nil, "", errors.New("the download link was not found on the release page - the site layout may have changed")
			}
			if strings.HasPrefix(found, "magnet:") {
				return nil, found, nil
			}
			if u, err := url.Parse(found); err == nil && at != nil {
				link = at.ResolveReference(u).String()
			}
		}
	}
	hdr := http.Header{"User-Agent": {c.ua}}
	return fetchRelease(ctx, c.http, link, hdr)
}
