package server_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	annotationRe = regexp.MustCompile(`(?m)^\s*//\s*@(Router|title)\b`)

	dirFlagRe = regexp.MustCompile(`swag init[^\n]*?-d\s+(\S+)`)
)

var skipDirs = []string{".git", "docs", "tmp", "migrations", "vendor"}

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
