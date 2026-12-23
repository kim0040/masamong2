package locales

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A catalog written through a shell with the wrong code page turns every non-ASCII letter into "?".
// Such a string still parses and passes the key-parity checks, so this looks at the text itself:
// the bot catalogs, the console strings and the answer language packs.
func TestCatalogTextSurvivedItsEncoding(t *testing.T) {
	files := map[string][]byte{}
	for _, fsys := range []fs.FS{FS, UIFS} {
		_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, ".json") {
				files[p], _ = fs.ReadFile(fsys, p)
			}
			return nil
		})
	}
	packs, _ := filepath.Glob(filepath.Join("..", "internal", "lang", "packs", "*.json"))
	for _, p := range packs {
		files[p], _ = os.ReadFile(p)
	}
	if len(files) < 15 {
		t.Fatalf("found only %d catalogs", len(files))
	}
	for name, raw := range files {
		var walk func(path string, v any)
		walk = func(path string, v any) {
			switch x := v.(type) {
			case string:
				if strings.Contains(x, "??") || strings.ContainsRune(x, '�') {
					t.Errorf("%s %s looks mangled by a wrong encoding: %q", name, path, x)
				}
			case map[string]any:
				for k, e := range x {
					walk(path+"."+k, e)
				}
			case []any:
				for _, e := range x {
					walk(path+"[]", e)
				}
			}
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		walk("", v)
	}
}

// "3 room(s)" is no way to talk: a number that changes a word has both, {n|# room|# rooms}.
func TestTextsChooseTheWordForANumber(t *testing.T) {
	both := regexp.MustCompile(`[a-záéíóúñ]\((s|es)\)`)
	for _, name := range []string{"en.json", "es.json", "ui/en.json", "ui/es.json"} {
		fsys := fs.FS(FS)
		if strings.HasPrefix(name, "ui/") {
			fsys = UIFS
		}
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			t.Fatal(err)
		}
		var texts map[string]string
		if err := json.Unmarshal(raw, &texts); err != nil {
			t.Fatal(err)
		}
		for key, text := range texts {
			if both.MatchString(text) {
				t.Errorf("%s %s: %q", name, key, text)
			}
		}
	}
}
