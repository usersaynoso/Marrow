package indexer

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"text/template"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
	"gopkg.in/yaml.v3"
)

// Definition is a Cardigann v11 indexer definition.
type Definition struct {
	ID           string   `yaml:"id"`
	Name         string   `yaml:"name"`
	Description  string   `yaml:"description"`
	Language     string   `yaml:"language"`
	Type         string   `yaml:"type"` // public, semi-private, private
	Encoding     string   `yaml:"encoding"`
	Links        []string `yaml:"links"`
	RequestDelay float64  `yaml:"requestDelay"`
	Caps         struct {
		CategoryMappings []struct {
			ID   string `yaml:"id"`
			Cat  string `yaml:"cat"`
			Desc string `yaml:"desc"`
		} `yaml:"categorymappings"`
		Categories map[string]string   `yaml:"categories"`
		Modes      map[string][]string `yaml:"modes"`
	} `yaml:"caps"`
	Settings []Setting    `yaml:"settings"`
	Login    *loginDef    `yaml:"login"`
	Search   searchDef    `yaml:"search"`
	Download *downloadDef `yaml:"download"`
}

// Setting is a user-facing option a definition asks for.
type Setting struct {
	Name    string            `yaml:"name" json:"name"`
	Type    string            `yaml:"type" json:"type"` // text, password, checkbox, select, info, info_*
	Label   string            `yaml:"label" json:"label"`
	Default string            `yaml:"default" json:"default"`
	Options map[string]string `yaml:"options" json:"options,omitempty"`
}

type loginDef struct {
	Path           string                 `yaml:"path"`
	SubmitPath     string                 `yaml:"submitpath"`
	Method         string                 `yaml:"method"`
	Form           string                 `yaml:"form"`
	Inputs         map[string]string      `yaml:"inputs"`
	SelectorInputs map[string]selectorDef `yaml:"selectorinputs"`
	Cookies        []string               `yaml:"cookies"`
	Headers        map[string]stringList  `yaml:"headers"`
	Error          []struct {
		Path     string       `yaml:"path"`
		Selector string       `yaml:"selector"`
		Message  *selectorDef `yaml:"message"`
	} `yaml:"error"`
	Test struct {
		Path     string `yaml:"path"`
		Selector string `yaml:"selector"`
	} `yaml:"test"`
}

type searchDef struct {
	Path            string                `yaml:"path"`
	Paths           []searchPath          `yaml:"paths"`
	Inputs          map[string]string     `yaml:"inputs"`
	Headers         map[string]stringList `yaml:"headers"`
	KeywordsFilters []filterDef           `yaml:"keywordsfilters"`
	AllowEmpty      bool                  `yaml:"allowEmptyInputs"`
	Error           []struct {
		Selector string `yaml:"selector"`
	} `yaml:"error"`
	Rows   rowsDef   `yaml:"rows"`
	Fields fieldList `yaml:"fields"`
}

type searchPath struct {
	Path          string            `yaml:"path"`
	Method        string            `yaml:"method"`
	Inputs        map[string]string `yaml:"inputs"`
	Categories    []string          `yaml:"categories"`
	InheritInputs *bool             `yaml:"inheritinputs"`
	Response      *struct {
		Type             string `yaml:"type"`
		NoResultsMessage string `yaml:"noResultsMessage"`
	} `yaml:"response"`
}

type rowsDef struct {
	selectorDef                     `yaml:",inline"`
	After                           int          `yaml:"after"`
	DateHeaders                     *selectorDef `yaml:"dateheaders"`
	Count                           *selectorDef `yaml:"count"`
	Multiple                        bool         `yaml:"multiple"`
	MissingAttributeEqualsNoResults bool         `yaml:"missingAttributeEqualsNoResults"`
}

type selectorDef struct {
	Selector          string            `yaml:"selector"`
	Attribute         string            `yaml:"attribute"`
	Text              *string           `yaml:"text"`
	Optional          bool              `yaml:"optional"`
	Default           *string           `yaml:"default"`
	Remove            string            `yaml:"remove"`
	Case              map[string]string `yaml:"case"`
	Filters           []filterDef       `yaml:"filters"`
	UseBeforeResponse bool              `yaml:"usebeforeresponse"`
}

type downloadDef struct {
	Method    string                `yaml:"method"`
	Selectors []selectorDef         `yaml:"selectors"`
	Headers   map[string]stringList `yaml:"headers"`
	Before    *struct {
		Path         string            `yaml:"path"`
		Method       string            `yaml:"method"`
		Inputs       map[string]string `yaml:"inputs"`
		PathSelector *selectorDef      `yaml:"pathselector"`
	} `yaml:"before"`
	InfoHash *struct {
		Hash              selectorDef `yaml:"hash"`
		Title             selectorDef `yaml:"title"`
		UseBeforeResponse bool        `yaml:"usebeforeresponse"`
	} `yaml:"infohash"`
}

// stringList accepts a YAML scalar or a sequence.
type stringList []string

func (s *stringList) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.SequenceNode {
		var l []string
		if err := n.Decode(&l); err != nil {
			return err
		}
		*s = l
		return nil
	}
	*s = []string{n.Value}
	return nil
}

// fieldList keeps the fields in file order: later fields may read earlier
// ones through .Result.
type fieldList []struct {
	Name string
	Def  selectorDef
}

func (f *fieldList) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return errors.New("search.fields must be a mapping")
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		var def selectorDef
		if err := n.Content[i+1].Decode(&def); err != nil {
			return fmt.Errorf("field %s: %w", n.Content[i].Value, err)
		}
		*f = append(*f, struct {
			Name string
			Def  selectorDef
		}{n.Content[i].Value, def})
	}
	return nil
}

type filterDef struct {
	Name string
	Args []string
}

func (f *filterDef) UnmarshalYAML(n *yaml.Node) error {
	var raw struct {
		Name string    `yaml:"name"`
		Args yaml.Node `yaml:"args"`
	}
	if err := n.Decode(&raw); err != nil {
		return err
	}
	f.Name = raw.Name
	switch raw.Args.Kind {
	case yaml.SequenceNode:
		for _, c := range raw.Args.Content {
			f.Args = append(f.Args, c.Value)
		}
	case yaml.ScalarNode:
		f.Args = []string{raw.Args.Value}
	}
	return nil
}

// ParseDefinition reads and sanity-checks a definition.
func ParseDefinition(src string) (*Definition, error) {
	var d Definition
	if err := yaml.Unmarshal([]byte(src), &d); err != nil {
		return nil, fmt.Errorf("the definition is not valid YAML: %w", err)
	}
	if d.ID == "" && d.Name == "" {
		return nil, errors.New("the definition has no id or name")
	}
	if len(d.Links) == 0 {
		return nil, errors.New("the definition lists no site links")
	}
	if d.Search.Path == "" && len(d.Search.Paths) == 0 {
		return nil, errors.New("the definition has no search path")
	}
	if len(d.Search.Fields) == 0 {
		return nil, errors.New("the definition has no search fields")
	}
	if d.Name == "" {
		d.Name = d.ID
	}
	return &d, nil
}

// UserSettings lists the options a user must fill in. Definitions without a
// settings block get the classic username and password when they log in.
func (d *Definition) UserSettings() []Setting {
	if len(d.Settings) > 0 {
		return d.Settings
	}
	if d.Login != nil {
		return []Setting{{Name: "username", Type: "text", Label: "Username"}, {Name: "password", Type: "password", Label: "Password"}}
	}
	return []Setting{}
}

// ---- templates

var tmplFuncs = template.FuncMap{
	"re_replace": func(s, pattern, repl string) string {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return s
		}
		return re.ReplaceAllString(s, dotnetRepl(repl))
	},
	"join": func(list any, sep string) string {
		switch l := list.(type) {
		case []string:
			return strings.Join(l, sep)
		}
		return fmt.Sprint(list)
	},
}

// dotnetRepl turns .NET's $1 group references into Go's ${1}.
var reGroupRef = regexp.MustCompile(`\$(\d+)`)

func dotnetRepl(s string) string { return reGroupRef.ReplaceAllString(s, "${$1}") }

// Go's "and"/"or" over strings behave as Cardigann expects; "eq"/"ne" too.
func render(tpl string, data map[string]any) (string, error) {
	if !strings.Contains(tpl, "{{") {
		return tpl, nil
	}
	t, err := template.New("").Funcs(tmplFuncs).Option("missingkey=zero").Parse(tpl)
	if err != nil {
		return "", fmt.Errorf("template %q: %w", tpl, err)
	}
	var b bytes.Buffer
	if err := t.Execute(&b, data); err != nil {
		return "", fmt.Errorf("template %q: %w", tpl, err)
	}
	return strings.ReplaceAll(b.String(), "<no value>", ""), nil
}

// ---- filters

var (
	reSpace   = regexp.MustCompile(`\s+`)
	reTimeAgo = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)?)\s*(sec|second|min|minute|h|hr|hour|d|day|w|wk|week|mo|mon|month|y|yr|year)s?\b`)
)

func applyFilters(s string, filters []filterDef, data map[string]any) (string, error) {
	for _, f := range filters {
		args := make([]string, len(f.Args))
		for i, a := range f.Args {
			r, err := render(a, data)
			if err != nil {
				return "", err
			}
			args[i] = r
		}
		arg := func(i int) string {
			if i < len(args) {
				return args[i]
			}
			return ""
		}
		switch f.Name {
		case "querystring":
			if u, err := url.Parse(s); err == nil {
				s = u.Query().Get(arg(0))
			}
		case "prepend":
			s = arg(0) + s
		case "append":
			s += arg(0)
		case "tolower":
			s = strings.ToLower(s)
		case "toupper":
			s = strings.ToUpper(s)
		case "replace":
			s = strings.ReplaceAll(s, arg(0), arg(1))
		case "re_replace":
			re, err := regexp.Compile(arg(0))
			if err != nil {
				return "", fmt.Errorf("re_replace: %w", err)
			}
			s = re.ReplaceAllString(s, dotnetRepl(arg(1)))
		case "regexp":
			re, err := regexp.Compile(arg(0))
			if err != nil {
				return "", fmt.Errorf("regexp: %w", err)
			}
			m := re.FindStringSubmatch(s)
			switch {
			case len(m) > 1:
				s = m[1]
			case len(m) == 1:
				s = m[0]
			default:
				s = ""
			}
		case "split":
			parts := strings.Split(s, arg(0))
			i, _ := strconv.Atoi(arg(1))
			if i < 0 {
				i += len(parts)
			}
			if i >= 0 && i < len(parts) {
				s = parts[i]
			} else {
				s = ""
			}
		case "trim":
			if arg(0) != "" {
				s = strings.Trim(s, arg(0))
			} else {
				s = strings.TrimSpace(s)
			}
		case "urldecode":
			if d, err := url.QueryUnescape(s); err == nil {
				s = d
			}
		case "urlencode":
			s = url.QueryEscape(s)
		case "htmldecode":
			s = html.UnescapeString(s)
		case "htmlencode":
			s = html.EscapeString(s)
		case "diacritics":
			s = stripDiacritics(s)
		case "validfilename":
			s = strings.Map(func(r rune) rune {
				if strings.ContainsRune(`<>:"/\|?*`, r) || r < 32 {
					return -1
				}
				return r
			}, s)
		case "jsonjoinarray":
			// Handled at extraction time for JSON rows; a no-op on text.
		case "dateparse", "timeparse":
			t, err := parseWithLayout(s, arg(0))
			if err != nil {
				return "", err
			}
			s = t.Format(time.RFC3339)
		case "timeago", "reltime":
			s = timeAgo(s, time.Now()).Format(time.RFC3339)
		case "fuzzytime":
			s = fuzzyTime(s, time.Now()).Format(time.RFC3339)
		case "validate":
			allowed := strings.FieldsFunc(strings.ToLower(arg(0)), func(r rune) bool {
				return r == ',' || r == '/' || r == ')' || r == '(' || r == '.' || r == ';' || r == '[' || r == ']' || r == '"' || r == '|' || r == ':'
			})
			var keep []string
			for _, w := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '/' || r == ' ' || r == '|' }) {
				for _, a := range allowed {
					if strings.EqualFold(strings.TrimSpace(a), w) {
						keep = append(keep, w)
						break
					}
				}
			}
			s = strings.Join(keep, ",")
		case "andmatch", "strdump", "hexdump":
			// andmatch is applied to rows; the dumps are debugging aids.
		default:
			return "", fmt.Errorf("unsupported filter %q", f.Name)
		}
	}
	return s, nil
}

func stripDiacritics(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		if !unicode.Is(unicode.Mn, r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// dotnetToGo converts a .NET custom date format into a Go layout. Layouts
// already written the Go way pass through.
func dotnetToGo(f string) string {
	if strings.Contains(f, "2006") || strings.Contains(f, "15:04") || strings.Contains(f, "Jan") || strings.Contains(f, "Mon") || strings.Contains(f, "_2") || regexp.MustCompile(`\b0[1-6]\b`).MatchString(f) {
		return f
	}
	tokens := []struct{ from, to string }{
		{"yyyy", "2006"}, {"yy", "06"}, {"MMMM", "January"}, {"MMM", "Jan"}, {"MM", "01"}, {"M", "1"},
		{"dddd", "Monday"}, {"ddd", "Mon"}, {"dd", "02"}, {"d", "2"},
		{"HH", "15"}, {"H", "15"}, {"hh", "03"}, {"h", "3"}, {"mm", "04"}, {"m", "4"}, {"ss", "05"}, {"s", "5"},
		{"fff", "000"}, {"ff", "00"}, {"f", "0"}, {"tt", "PM"}, {"zzz", "-07:00"}, {"zz", "-07"}, {"z", "-7"}, {"K", "Z07:00"},
	}
	var b strings.Builder
	for i := 0; i < len(f); {
		if f[i] == '\'' { // quoted literal
			if j := strings.IndexByte(f[i+1:], '\''); j >= 0 {
				b.WriteString(f[i+1 : i+1+j])
				i += j + 2
				continue
			}
		}
		matched := false
		for _, t := range tokens {
			if strings.HasPrefix(f[i:], t.from) {
				b.WriteString(t.to)
				i += len(t.from)
				matched = true
				break
			}
		}
		if !matched {
			b.WriteByte(f[i])
			i++
		}
	}
	return b.String()
}

func parseWithLayout(s, layout string) (time.Time, error) {
	s = strings.TrimSpace(reSpace.ReplaceAllString(s, " "))
	goLayout := dotnetToGo(layout)
	if t, err := time.Parse(goLayout, s); err == nil {
		if t.Year() == 0 {
			now := time.Now()
			t = t.AddDate(now.Year(), 0, 0)
			if t.After(now.Add(48 * time.Hour)) {
				t = t.AddDate(-1, 0, 0)
			}
		}
		return t, nil
	}
	if t := fuzzyTime(s, time.Now()); !t.IsZero() {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("could not read %q as a date (%s)", s, layout)
}

// timeAgo reads "2 hours ago", "1 year 3 months", "5d".
func timeAgo(s string, now time.Time) time.Time {
	l := strings.ToLower(s)
	if strings.Contains(l, "now") || strings.Contains(l, "just") {
		return now
	}
	t := now
	found := false
	for _, m := range reTimeAgo.FindAllStringSubmatch(l, -1) {
		n, _ := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", "."), 64)
		found = true
		var unit time.Duration
		switch {
		case strings.HasPrefix(m[2], "s"):
			unit = time.Second
		case m[2] == "mo" || strings.HasPrefix(m[2], "mon"):
			unit = 30 * 24 * time.Hour
		case strings.HasPrefix(m[2], "m"):
			unit = time.Minute
		case strings.HasPrefix(m[2], "h"):
			unit = time.Hour
		case strings.HasPrefix(m[2], "d"):
			unit = 24 * time.Hour
		case strings.HasPrefix(m[2], "w"):
			unit = 7 * 24 * time.Hour
		case strings.HasPrefix(m[2], "y"):
			unit = 365 * 24 * time.Hour
		}
		t = t.Add(-time.Duration(n * float64(unit)))
	}
	if !found {
		return time.Time{}
	}
	return t
}

var fuzzyLayouts = []string{time.RFC3339, time.RFC1123Z, time.RFC1123, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02", "02-01-2006 15:04", "02.01.2006 15:04", "02/01/2006", "Jan 2 2006", "Jan 2, 2006", "2 Jan 2006", "02 Jan 2006 15:04", "Jan 02 2006 15:04"}

func fuzzyTime(s string, now time.Time) time.Time {
	s = strings.TrimSpace(reSpace.ReplaceAllString(s, " "))
	l := strings.ToLower(s)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	clock := func(rest string) time.Duration {
		for _, layout := range []string{"15:04:05", "15:04", "3:04 PM", "3:04PM"} {
			if t, err := time.Parse(layout, strings.ToUpper(strings.TrimSpace(rest))); err == nil {
				return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute + time.Duration(t.Second())*time.Second
			}
		}
		return 0
	}
	switch {
	case strings.HasPrefix(l, "today"):
		return day.Add(clock(strings.TrimLeft(l[5:], " ,at")))
	case strings.HasPrefix(l, "yesterday"):
		return day.Add(-24 * time.Hour).Add(clock(strings.TrimLeft(l[9:], " ,at")))
	}
	if t := timeAgo(s, now); !t.IsZero() {
		return t
	}
	for _, layout := range fuzzyLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 1e8 {
		if n > 1e12 {
			n /= 1000
		}
		return time.Unix(n, 0)
	}
	return time.Time{}
}

var reSize = regexp.MustCompile(`(?i)([\d.,]+)\s*([kmgtp]?)(i?)(b|o)?`)

// parseSize reads "1.4 GB", "700 MiB", "1,234.5 MB" or plain bytes.
func parseSize(s string) int64 {
	s = strings.TrimSpace(s)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n
	}
	m := reSize.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	num := m[1]
	// "1,234.5" has a thousands comma; "1,5" has a decimal comma.
	if strings.Contains(num, ",") && strings.Contains(num, ".") {
		num = strings.ReplaceAll(num, ",", "")
	} else {
		num = strings.ReplaceAll(num, ",", ".")
	}
	f, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return 0
	}
	mult := map[string]float64{"": 1, "k": 1 << 10, "m": 1 << 20, "g": 1 << 30, "t": 1 << 40, "p": 1 << 50}[strings.ToLower(m[2])]
	return int64(f * mult)
}
