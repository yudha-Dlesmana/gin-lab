//go:build scaffold

package scaffold_test

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// exampleOwned is the list of paths the example brings with it, written out here so the
// test states it instead of reading it back from the tool.
func exampleOwned(rel string) bool {
	return strings.HasPrefix(rel, "internal/example/") ||
		(path.Dir(rel) == "migrations" && strings.HasSuffix(rel, ".sql")) ||
		rel == "cmd/server/test/scaffold_markers_test.go"
}

func goIn(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go %s in the scaffolded service: %v\n%s", strings.Join(args, " "), err, out)
	}

	return string(out)
}

func TestTheExampleLeavesNoTrace(t *testing.T) {
	_, out := scaffoldBoilerplate(t)

	if _, err := os.Stat(filepath.Join(out, "internal", "example")); err == nil {
		t.Error("internal/example was copied")
	}

	traces := []string{"scaffold:", "internal/example", "SETTLEMENT", "Settlement"}
	err := filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(out, p)
		for _, trace := range traces {
			if bytes.Contains(content, []byte(trace)) {
				t.Errorf("%s still contains %q", rel, trace)
			}
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestOnlyThePlaceholderMigrationIsLeft(t *testing.T) {
	_, out := scaffoldBoilerplate(t)

	sqls, err := filepath.Glob(filepath.Join(out, "migrations", "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range sqls {
		got = append(got, filepath.Base(p))
	}
	want := []string{"000001_create_xxx_table.down.sql", "000001_create_xxx_table.up.sql"}
	if !slices.Equal(got, want) {
		t.Fatalf("migrations = %v, want %v: the example's migrations would create its tables in "+
			"the new service, and an empty directory fails //go:embed *.sql", got, want)
	}

	for _, name := range want {
		embedded, err := os.ReadFile(filepath.Join("..", "placeholder", name))
		if err != nil {
			t.Fatal(err)
		}
		written, err := os.ReadFile(filepath.Join(out, "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(embedded, written) {
			t.Errorf("%s differs from tools/scaffold/placeholder/%s", name, name)
		}
	}
}

func TestTheStrippedServiceBuildsAndItsUnitTestsPass(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and tests a whole service")
	}
	_, out := scaffoldBoilerplate(t)

	goIn(t, out, "build", "./...")
	goIn(t, out, "vet", "-tags", "testbridge", "./...")

	var pkgs []string
	for _, pkg := range strings.Fields(goIn(t, out, "list", "./...")) {
		if strings.HasSuffix(pkg, "/test") {
			pkgs = append(pkgs, pkg)
		}
	}
	if len(pkgs) == 0 {
		t.Fatal("no test packages in the scaffolded service")
	}
	goIn(t, out, append([]string{"test", "-tags", "testbridge", "-count=1"}, pkgs...)...)
}

func TestExampleOwnedPathsAreNotCopied(t *testing.T) {
	src := fakeSource(t, map[string]string{
		"internal/example/module.go":               "package example\n",
		"internal/example/test/route_test.go":      "package example_test\n",
		"internal/examples/kept.go":                "package examples\n",
		"migrations/000002_seed.up.sql":            "INSERT 1;\n",
		"migrations/apply.go":                      "package migrations\n",
		"migrations/test/apply_test.go":            "package migrations_test\n",
		"migrations/test/fixture.sql":              "SELECT 1;\n",
		"cmd/server/test/scaffold_markers_test.go": "package server_test\n",
		"cmd/server/test/docs_test.go":             "package server_test\n",
	})
	out := filepath.Join(t.TempDir(), "svc")
	if r := scaffold(t, "-src", src, "-name", "order", "-out", out); r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.stderr)
	}

	want := []string{
		".gitignore",
		"cmd/server/test/docs_test.go",
		"go.mod",
		"internal/examples/kept.go",
		"migrations/000001_create_xxx_table.down.sql",
		"migrations/000001_create_xxx_table.up.sql",
		"migrations/apply.go",
		"migrations/embed.go",
		"migrations/test/apply_test.go",
		"migrations/test/fixture.sql",
		"tracked.txt",
		"untracked.txt",
	}
	if got := filesUnder(t, out); !slices.Equal(got, want) {
		t.Errorf("copied %v\nwant   %v\nonly internal/example/, the .sql files directly in "+
			"migrations/ and the marker test belong to the example", got, want)
	}
}

func TestMarkersInGoAreAppliedAndDeadImportsRemoved(t *testing.T) {
	src := fakeSource(t, map[string]string{
		"internal/wire/wire.go": `package wire

import (
	"fmt"
	"strings"
)

func Wire() string {
	// scaffold:drop-begin
	_ = strings.ToUpper("x")
	// scaffold:drop-end
	return fmt.Sprint(
		// scaffold:keep "kept",
	)
}
`,
	})
	out := filepath.Join(t.TempDir(), "svc")
	if r := scaffold(t, "-src", src, "-name", "order", "-out", out); r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.stderr)
	}

	got, err := os.ReadFile(filepath.Join(out, "internal", "wire", "wire.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"scaffold:", "strings", "ToUpper"} {
		if bytes.Contains(got, []byte(gone)) {
			t.Errorf("wire.go still contains %q:\n%s", gone, got)
		}
	}
	if !bytes.Contains(got, []byte("\n\t\t\"kept\",\n")) {
		t.Errorf("the keep line was not turned into code at its own indentation:\n%s", got)
	}
	goIn(t, out, "build", "./...")
}

func TestMarkersInYAMLKeepTheirIndentation(t *testing.T) {
	src := fakeSource(t, map[string]string{
		"deploy/configmap.yaml": "data:\n" +
			"  A: \"1\"\n" +
			"  # scaffold:keep B: \"2\"\n" +
			"\n" +
			"  # scaffold:drop-begin\n" +
			"  C: \"3\"\n" +
			"\n" +
			"  # scaffold:drop-end\n" +
			"  D: \"4\"\n",
		".env.example": "A=1\n# scaffold:keep B=2\n# scaffold:drop-begin\nC=3\n# scaffold:drop-end\nD=4\n",
	})
	out := filepath.Join(t.TempDir(), "svc")
	if r := scaffold(t, "-src", src, "-name", "order", "-out", out); r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.stderr)
	}

	for rel, want := range map[string]string{
		"deploy/configmap.yaml": "data:\n  A: \"1\"\n  B: \"2\"\n\n  D: \"4\"\n",
		".env.example":          "A=1\nB=2\nD=4\n",
	} {
		got, err := os.ReadFile(filepath.Join(out, rel))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%s =\n%q\nwant\n%q\nYAML nests by spaces, so a keep line that loses or "+
				"gains one moves the key out of data:", rel, got, want)
		}
	}
}

func TestUnbalancedRegionsStopTheRun(t *testing.T) {
	cases := map[string]struct {
		content string
		line    string
	}{
		"never closed":      {"A=1\n# scaffold:drop-begin\nB=2\n", "line 2"},
		"end without begin": {"A=1\nB=2\n# scaffold:drop-end\n", "line 3"},
		"nested":            {"# scaffold:drop-begin\n# scaffold:drop-begin\n# scaffold:drop-end\n", "line 2"},
	}
	for name, tc := range cases {
		src := fakeSource(t, map[string]string{"deploy/broken.yaml": tc.content})
		out := filepath.Join(t.TempDir(), "svc")
		r := scaffold(t, "-src", src, "-name", "order", "-out", out)

		if r.code != 1 {
			t.Errorf("%s: exit %d, want 1 — a region that cannot be resolved means the tool "+
				"would either keep example code or drop the rest of the file", name, r.code)
		}
		if !strings.Contains(r.stderr, "deploy/broken.yaml") || !strings.Contains(r.stderr, tc.line) {
			t.Errorf("%s: stderr = %q, want it to name deploy/broken.yaml and %s", name, r.stderr, tc.line)
		}
		assertNotCreated(t, out)
	}
}
