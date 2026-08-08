package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The CI guard `make docs && git diff --exit-code docs/` proves the spec in the
// repository matches what swag generates today. It cannot prove the spec matches
// the routes: swag only reads the packages listed after -d, so a module missing
// from that list is invisible to the generator and therefore invisible to the
// guard too. Regenerating with the same incomplete list yields the same
// incomplete spec, byte for byte, and the diff stays empty. --parseInternal does
// not close the hole either — it lets swag resolve internal *types*, it does not
// go looking for annotations.
//
// So the failure mode is a new module whose handlers carry @Router comments,
// whose routes answer correctly, and whose paths never appear in the spec. No
// error, no warning, and a green build. These two tests are the only thing that
// notices.

var (
	// The annotations that make swag emit something: @Router per operation and
	// @title for the general API info block. Anything else (@Summary, @Param)
	// only decorates an operation that already has a @Router beside it.
	annotationRe = regexp.MustCompile(`(?m)^\s*//\s*@(Router|title)\b`)

	// -d takes one comma-separated list. Captured up to whitespace so the flags
	// that follow it (-g, -o, --parseInternal) stay out.
	dirFlagRe = regexp.MustCompile(`swag init[^\n]*?-d\s+(\S+)`)
)

// skipDirs are directories that cannot hold hand-written annotations: docs is
// swag's own output and would make the test read its own result, and the rest
// hold no Go source at all.
var skipDirs = []string{".git", "docs", "tmp", "migrations", "vendor"}

// moduleRoot walks up from the package directory until it finds go.mod, so the
// test keeps working if this file ever moves.
func moduleRoot(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}

	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no go.mod found above %s", dir)
		}
		dir = parent
	}
}

// annotatedPackages returns every package holding a swag annotation, named the
// way make/dev.mk names them: ./cmd/server, ./internal/example.
func annotatedPackages(t *testing.T, root string) []string {
	t.Helper()

	var found []string

	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && slices.Contains(skipDirs, d.Name()) {
				return filepath.SkipDir
			}

			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !annotationRe.Match(src) {
			return nil
		}

		rel, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}
		pkg := "./" + filepath.ToSlash(rel)
		if !slices.Contains(found, pkg) {
			found = append(found, pkg)
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}

	slices.Sort(found)

	return found
}

// docsTargetPackages returns the -d list of the docs target, read from the
// makefile rather than duplicated here. Duplicating it would leave two lists to
// keep in sync, which is the very problem being guarded against.
func docsTargetPackages(t *testing.T, root string) []string {
	t.Helper()

	mk, err := os.ReadFile(filepath.Join(root, "make", "dev.mk"))
	if err != nil {
		t.Fatalf("read make/dev.mk: %v", err)
	}

	m := dirFlagRe.FindSubmatch(mk)
	if m == nil {
		t.Fatalf("no `swag init ... -d <list>` found in make/dev.mk; the docs target changed shape and this test no longer reads it")
	}

	listed := strings.Split(string(m[1]), ",")
	for i, pkg := range listed {
		listed[i] = strings.TrimSuffix(strings.TrimSpace(pkg), "/")
	}
	slices.Sort(listed)

	return listed
}

func TestDocsTargetListsEveryAnnotatedPackage(t *testing.T) {
	root := moduleRoot(t)

	listed := docsTargetPackages(t, root)

	for _, pkg := range annotatedPackages(t, root) {
		if !slices.Contains(listed, pkg) {
			t.Errorf("%s carries swag annotations but is missing from the -d list in make/dev.mk (listed: %s).\n"+
				"Its routes are absent from docs/ and neither swag nor the CI diff guard can say so; append it to -d.",
				pkg, strings.Join(listed, ","))
		}
	}
}

// The other direction: an entry that no longer holds annotations. Harmless to
// swag, which is exactly why it survives — a renamed or deleted module leaves
// the old path behind, and the next reader takes the list as the answer to
// "which packages carry annotations" when it has quietly stopped being that.
func TestDocsTargetListsNothingStale(t *testing.T) {
	root := moduleRoot(t)

	annotated := annotatedPackages(t, root)

	for _, pkg := range docsTargetPackages(t, root) {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(pkg))); err != nil {
			t.Errorf("%s is in the -d list in make/dev.mk but does not exist: %v", pkg, err)

			continue
		}
		if !slices.Contains(annotated, pkg) {
			t.Errorf("%s is in the -d list in make/dev.mk but carries no swag annotation; drop it or the list stops describing what it claims to", pkg)
		}
	}
}
