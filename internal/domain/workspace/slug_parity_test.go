package workspace_test

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

var updateSlugParity = flag.Bool("update-slug-parity", false, "rewrite testdata/slugify_parity.json")

// slugParityTitles are the titles of testdata/slugify_parity.json. The frontend's slugify
// (frontend/src/stores/exportProfiles.ts) reads the same file and must give the same slugs
// (LW-208).
var slugParityTitles = []string{
	"Impressão Gráfica", "  --Ebook (Kindle)!! ", "Straße & Œuvre", "日本語", "",
	"Þór", "ħaŋ", "ı", "ﬁle", "x²", "ＡＢＣ", "İstanbul", "éclair", "Ĳssel", "ŉ",
	"Łódź", "Ærø", "Đoàn Thị Điểm", "ſ long s", "ĸra", "Ŀl", "Ŧest", "Ŵales", "Ÿpres",
	"a​b", "tab\tand\nnewline", "--a--b--", "Ω and π", "Ñandú", "Øresund", "œuvre",
	"Ελληνικά", "Кириллица", "🙂 emoji", "ǟ", "ÀÉÎÕÜ",
	"0123456789 ABC", "abc-def_ghi.jkl", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa b",
	"ááááááááááááááááááááááááááááááááááááááááááááááááááááááááááááááá-x",
	"ßßßßßßßßßßßßßßßßßßßßßßßßßßßßßßßß-x",
	"Tiếng Việt", "ǅemal", "ǄEMAL", "Ｂｏｏｋ　１", "Capítulo ٣", "Part ۴۵", "Chapter १०", "𝟗 Lives", "𝟡𝟬", "℡ list", "a½b", "Ơn Ưu",
}

type slugParityCase struct {
	Title string `json:"title"`
	Slug  string `json:"slug"`
}

func TestSlugify_ParityFixture(t *testing.T) {
	path := filepath.Join("testdata", "slugify_parity.json")
	got := make([]slugParityCase, len(slugParityTitles))
	for i, title := range slugParityTitles {
		got[i] = slugParityCase{Title: title, Slug: workspace.Slugify(title)}
	}
	data, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	if *updateSlugParity {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s (run with -update-slug-parity to create): %v", path, err)
	}
	if string(want) != string(data) {
		t.Fatalf("%s is stale: run go test -run SlugParity -update-slug-parity ./internal/domain/workspace/ and review the diff", path)
	}
}
