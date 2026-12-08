package api

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestParseChangelog(t *testing.T) {
	text := "# Histórico\r\n\r\n## [Não lançado]\r\n### Adicionado\r\n- Um item\r\n  continua aqui\r\n* Outro item\r\n\r\n## [0.1.0] - 2026-01-02\r\n### Alterado\r\n- `código`\r\n\r\n[0.1.0]: https://example.org\r\n"
	want := []changelogEntry{
		{Version: "Não lançado", Blocks: []changelogBlock{}, Sections: []changelogSection{{Title: "Adicionado", Items: []string{"Um item continua aqui", "Outro item"}, Blocks: []changelogBlock{{Type: "lista", Items: []string{"Um item continua aqui", "Outro item"}}}}}},
		{Version: "0.1.0", Date: "2026-01-02", Blocks: []changelogBlock{}, Sections: []changelogSection{{Title: "Alterado", Items: []string{"`código`"}, Blocks: []changelogBlock{{Type: "lista", Items: []string{"`código`"}}}}}},
	}
	if got := parseChangelog(text); !reflect.DeepEqual(got, want) {
		t.Fatalf("changelog = %#v, expected %#v", got, want)
	}
}

func TestParseChangelogPreservesParagraphsAndCode(t *testing.T) {
	text := "## [1.0.0] - 2026-11-12\nPrimeira linha\ncontinuação.\n\nOutro parágrafo.\n\n### Adicionado\n- Item\n  continuação\n\nTexto depois da lista.\n\n```json\n{\n  \"valor\": 1\n}\n```\n\n- Outro item\n\n[1.0.0]: https://example.org\n"
	want := []changelogEntry{{
		Version: "1.0.0", Date: "2026-11-12",
		Blocks: []changelogBlock{{Type: "paragrafo", Text: "Primeira linha continuação."}, {Type: "paragrafo", Text: "Outro parágrafo."}},
		Sections: []changelogSection{{
			Title: "Adicionado", Items: []string{"Item continuação", "Outro item"},
			Blocks: []changelogBlock{
				{Type: "lista", Items: []string{"Item continuação"}},
				{Type: "paragrafo", Text: "Texto depois da lista."},
				{Type: "codigo", Language: "json", Text: "{\n  \"valor\": 1\n}"},
				{Type: "lista", Items: []string{"Outro item"}},
			},
		}},
	}}
	if got := parseChangelog(text); !reflect.DeepEqual(got, want) {
		t.Fatalf("changelog = %#v, expected %#v", got, want)
	}
}

func TestVersion(t *testing.T) {
	resp := httptest.NewRecorder()
	(&panel{}).version(resp, httptest.NewRequest("GET", "/api/versao", nil))
	var body struct {
		Version   string           `json:"versao"`
		Changelog []changelogEntry `json:"changelog"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil || body.Version == "" || len(body.Changelog) == 0 {
		t.Fatalf("invalid response: %s (error: %v)", resp.Body.String(), err)
	}
}

// A release build shows, before its own notes, what main has beyond it: the unreleased
// section (when it has content) and the newer versions, published or only in main.
func TestWithMain(t *testing.T) {
	installed := parseChangelog("## [Não lançado]\n\n## [0.2.1] - 2026-11-12\n### Corrigido\n- a\n\n## [0.2.0] - 2026-11-12\n- b\n")
	main := parseChangelog("## [Não lançado]\n### Adicionado\n- novo\n\n## [0.4.0] - 2026-11-14\n- d\n\n## [0.3.0] - 2026-11-13\n### Adicionado\n- c\n\n## [0.2.1] - 2026-11-12\n### Corrigido\n- a\n\n## [0.2.0] - 2026-11-12\n- b\n")
	pending := func(entries []changelogEntry) []string {
		var out []string
		for _, e := range entries {
			out = append(out, e.Version+":"+e.Pending)
		}
		return out
	}
	// 0.3.0 is the newest published release; 0.4.0 is tagged in main but still a draft.
	if got, want := pending(withMain(installed, main, "0.2.1", "v0.3.0")), []string{"Não lançado:", "0.4.0:main", "0.3.0:publicada", "0.2.1:", "0.2.0:"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("withMain = %v, quer %v", got, want)
	}
	if got := pending(withMain(installed, main, "0.2.1", "")); got[1] != "0.4.0:posterior" || got[2] != "0.3.0:posterior" {
		t.Fatalf("releases desconhecidas: %v", got)
	}
	// An unreleased section with only empty headings is not shown.
	emptyUnreleased := parseChangelog("## [Não lançado]\n### Adicionado\n\n## [0.2.1] - 2026-11-12\n- a\n")
	if got := withMain(installed, emptyUnreleased, "0.2.1", "v0.2.1"); len(got) != 2 || got[0].Version != "0.2.1" {
		t.Fatalf("seção vazia da main exibida: %+v", got)
	}
}
