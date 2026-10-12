//go:build scaffold

package scaffold_test

import (
	"path/filepath"
	"regexp"
	"testing"
)

func TestTheToolUsesTheSameGoAsTheBoilerplate(t *testing.T) {
	goLine := regexp.MustCompile(`(?m)^go (\S+)$`)

	root := goLine.FindStringSubmatch(read(t, filepath.Join(repoRoot(t), "go.mod")))
	tool := goLine.FindStringSubmatch(read(t, filepath.Join("..", "go.mod")))
	if root == nil || tool == nil {
		t.Fatal("a go.mod has no go line")
	}

	if root[1] != tool[1] {
		t.Errorf("tools/scaffold/go.mod says Go %s, the boilerplate Go %s. The scaffold CI job "+
			"installs the tool's version and then builds a service that asks for the other, so "+
			"every run downloads a second toolchain", tool[1], root[1])
	}
}
