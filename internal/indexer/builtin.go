package indexer

import (
	"embed"
	"sort"
	"strings"
)

//go:embed builtin/*.yml
var builtinFS embed.FS

// openTrackers go on magnets built from a bare hash for public indexers.
var openTrackers = []string{
	"udp://tracker.opentrackr.org:1337/announce",
	"udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce",
	"udp://exodus.desync.com:6969/announce",
	"udp://open.demonii.com:1337/announce",
}

// Builtin is a ready-made definition for a public indexer.
type Builtin struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	URL            string    `json:"url"`
	Settings       []Setting `json:"settings"`
	DefinitionYAML string    `json:"definition_yaml"`
}

// Catalogue lists the built-in definitions, by name.
func Catalogue() []Builtin {
	entries, _ := builtinFS.ReadDir("builtin")
	var out []Builtin
	for _, e := range entries {
		raw, err := builtinFS.ReadFile("builtin/" + e.Name())
		if err != nil {
			continue
		}
		def, err := ParseDefinition(string(raw))
		if err != nil {
			continue
		}
		b := Builtin{ID: def.ID, Name: def.Name, Description: def.Description, Settings: def.UserSettings(), DefinitionYAML: string(raw)}
		if len(def.Links) > 0 {
			b.URL = def.Links[0]
		}
		if b.Settings == nil {
			b.Settings = []Setting{}
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}
