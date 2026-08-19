package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// sections returns the name of every top-level section of Config, e.g. "Downstream".
func sections(t *testing.T) []string {
	t.Helper()

	typ := reflect.TypeFor[Config]()

	names := make([]string, 0, typ.NumField())
	for i := range typ.NumField() {
		names = append(names, typ.Field(i).Name)
	}

	return names
}

// productionSources lists every .go file that ships in the binary: no tests, no
// generated docs, and not internal/config itself, which defines the sections and
// would vouch for all of them.
func productionSources(t *testing.T, root string) []string {
	t.Helper()

	skip := map[string]struct{}{
		".git": {}, "docs": {}, "deploy": {}, ".github": {},
	}
	configDir := filepath.Join(root, "internal", "config")

	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if _, ok := skip[d.Name()]; ok || path == configDir {
				return fs.SkipDir
			}

			return nil
		}
		if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			files = append(files, path)
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	if len(files) == 0 {
		t.Fatalf("no production .go files found under %s", root)
	}

	return files
}

func readers(t *testing.T, files []string, use *regexp.Regexp) []string {
	t.Helper()

	var found []string
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		if use.Match(src) {
			found = append(found, f)
		}
	}

	return found
}

// unwired names the sections that deliberately have no reader yet: infrastructure
// the boilerplate ships for the first business module to pick up. Every entry has
// to carry its reason, and the test below fails once one of them gains a reader,
// so an exception cannot outlive the reason it was granted for.
var unwired = map[string]string{
	"Outbound": "internal/httpclient ships configured but has no caller until a module makes an outbound call",
	"RabbitMQ": "step 1 of the broker work: the keys exist, internal/infra does not dial them yet",
}

func TestEverySectionOfConfigIsReadSomewhere(t *testing.T) {
	root := moduleRoot(t)
	files := productionSources(t, root)

	for _, section := range sections(t) {
		use := regexp.MustCompile(`\.` + section + `\b`)
		read := len(readers(t, files, use)) > 0
		reason, excused := unwired[section]

		switch {
		case !read && !excused:
			t.Errorf("config section %s is read by no production file.\n"+
				"Its keys still pass the .env.example and ConfigMap parity tests, because those ask "+
				"whether a key exists everywhere, never whether anything still uses it. Delete the "+
				"section together with its keys, wire it up, or add it to unwired with a reason.", section)

		case read && excused:
			t.Errorf("config section %s is listed in unwired (%q) but something reads it now.\n"+
				"Drop the entry: an exception nobody rechecks is how a dead section survives the "+
				"next deletion.", section, reason)
		}
	}
}
