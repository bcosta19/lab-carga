package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/bcosta19/lab-carga"
	"github.com/bcosta19/lab-carga/internal/feedback"
	"github.com/bcosta19/lab-carga/internal/update"
	"github.com/bcosta19/lab-carga/internal/version"
)

type changelogBlock struct {
	Type     string   `json:"tipo"`
	Text     string   `json:"texto,omitempty"`
	Language string   `json:"linguagem,omitempty"`
	Items    []string `json:"itens,omitempty"`
}

type changelogSection struct {
	Title  string           `json:"titulo"`
	Items  []string         `json:"itens"`
	Blocks []changelogBlock `json:"blocos"`
}

type changelogEntry struct {
	Version  string             `json:"versao"`
	Date     string             `json:"data"`
	Sections []changelogSection `json:"secoes"`
	Blocks   []changelogBlock   `json:"blocos"`
	// Set for versions newer than the installed one: publicada, main or posterior.
	Pending string `json:"pendente,omitempty"`
}

const unreleasedVersion = "Não lançado"

type versionResponse struct {
	Version   string           `json:"versao"`
	Changelog []changelogEntry `json:"changelog"`
	// The unreleased and not-installed entries come from the default branch on GitHub.
	FromMain  bool   `json:"da_main"`
	MainError string `json:"erro_main,omitempty"`
}

// version responds with the running version and its notes. A release build also shows what
// came after it, read from the CHANGELOG.md of the default branch on GitHub: its own
// "Não lançado" section was frozen at the tag and says nothing about the current main.
func (p *panel) version(w http.ResponseWriter, r *http.Request) {
	resp := versionResponse{Version: version.Version, Changelog: parseChangelog(labcarga.Changelog)}
	released := update.Released(version.Version)
	if released && p.updates != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		text, err := p.updates.MainChangelog(ctx)
		switch {
		case err == nil:
			// The newest published release separates what can be installed from what is only in main.
			latest := ""
			if rel, err := p.updates.Latest(ctx, false); err == nil && rel != nil {
				latest = rel.Tag
			}
			resp.Changelog, resp.FromMain = withMain(resp.Changelog, parseChangelog(text), version.Version, latest), true
		case errors.Is(err, context.DeadlineExceeded):
			resp.MainError = "o GitHub demorou a responder; tente de novo em instantes"
		case !errors.Is(err, feedback.ErrNotConfigured):
			resp.MainError = err.Error()
		}
	}
	if released && !resp.FromMain {
		resp.Changelog = withoutUnreleased(resp.Changelog)
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, resp)
}

// Pending values: what a version newer than the installed one is.
const (
	pendingPublished = "publicada" // a published release, ready to install
	pendingMain      = "main"      // only in main: tagged later or waiting as a draft
	pendingUnknown   = "posterior" // the published releases could not be read
)

// withMain puts before the installed notes what the default branch has beyond them: its
// "Não lançado" section (when it has content) and the versions newer than the installed one,
// told apart by latest, the newest published release ("" when unknown).
func withMain(installed, main []changelogEntry, current, latest string) []changelogEntry {
	out := []changelogEntry{}
	for _, e := range main {
		switch {
		case e.Version == unreleasedVersion:
			if hasContent(e) {
				out = append(out, e)
			}
		case update.Newer(e.Version, current):
			switch {
			case latest == "":
				e.Pending = pendingUnknown
			case update.Newer(e.Version, latest):
				e.Pending = pendingMain
			default:
				e.Pending = pendingPublished
			}
			out = append(out, e)
		}
	}
	return append(out, withoutUnreleased(installed)...)
}

func hasContent(e changelogEntry) bool {
	if len(e.Blocks) > 0 {
		return true
	}
	for _, s := range e.Sections {
		if len(s.Blocks) > 0 {
			return true
		}
	}
	return false
}

func withoutUnreleased(entries []changelogEntry) []changelogEntry {
	out := make([]changelogEntry, 0, len(entries))
	for _, e := range entries {
		if e.Version != unreleasedVersion {
			out = append(out, e)
		}
	}
	return out
}

func parseChangelog(text string) []changelogEntry {
	entries := []changelogEntry{}
	var blocks *[]changelogBlock
	var section *changelogSection
	var codeLines []string
	var codeLanguage string
	inCode, separated := false, true

	flushCode := func() {
		*blocks = append(*blocks, changelogBlock{Type: "codigo", Text: strings.Join(codeLines, "\n"), Language: codeLanguage})
		codeLines = nil
		inCode = false
		separated = true
	}
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if inCode {
			if strings.HasPrefix(line, "```") {
				flushCode()
			} else {
				codeLines = append(codeLines, raw)
			}
			continue
		}
		if strings.HasPrefix(line, "## [") {
			header := strings.TrimPrefix(line, "## [")
			end := strings.IndexByte(header, ']')
			if end < 0 {
				continue
			}
			date := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(header[end+1:]), "-"))
			entries = append(entries, changelogEntry{Version: header[:end], Date: date, Sections: []changelogSection{}, Blocks: []changelogBlock{}})
			blocks = &entries[len(entries)-1].Blocks
			section = nil
			separated = true
			continue
		}
		if blocks == nil {
			continue
		}
		if strings.HasPrefix(line, "### ") {
			e := &entries[len(entries)-1]
			e.Sections = append(e.Sections, changelogSection{Title: strings.TrimSpace(strings.TrimPrefix(line, "### ")), Items: []string{}, Blocks: []changelogBlock{}})
			section = &e.Sections[len(e.Sections)-1]
			blocks = &section.Blocks
			separated = true
			continue
		}
		if strings.HasPrefix(line, "```") {
			inCode = true
			codeLanguage = strings.TrimSpace(strings.TrimPrefix(line, "```"))
			continue
		}
		if line == "" {
			separated = true
			continue
		}
		// Reference definitions are metadata, not release text.
		if strings.HasPrefix(line, "[") && strings.Contains(line, "]: ") {
			separated = true
			continue
		}
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
			item := strings.TrimSpace(line[2:])
			if len(*blocks) == 0 || (*blocks)[len(*blocks)-1].Type != "lista" {
				*blocks = append(*blocks, changelogBlock{Type: "lista"})
			}
			last := &(*blocks)[len(*blocks)-1]
			last.Items = append(last.Items, item)
			if section != nil {
				section.Items = append(section.Items, item)
			}
			separated = false
			continue
		}
		if !separated && len(*blocks) > 0 {
			last := &(*blocks)[len(*blocks)-1]
			switch last.Type {
			case "lista":
				last.Items[len(last.Items)-1] += " " + line
				if section != nil {
					section.Items[len(section.Items)-1] += " " + line
				}
				continue
			case "paragrafo":
				last.Text += " " + line
				continue
			}
		}
		*blocks = append(*blocks, changelogBlock{Type: "paragrafo", Text: line})
		separated = false
	}
	if inCode {
		flushCode()
	}
	return entries
}
