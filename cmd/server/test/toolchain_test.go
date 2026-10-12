package server_test

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

var (
	goDirectiveRe = regexp.MustCompile(`(?m)^go (\S+)$`)
	buildImageRe  = regexp.MustCompile(`(?m)^FROM\s+(?:--platform=\S+\s+)?golang:(\S+?)-alpine\b`)
	patchRe       = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
)

func readRoot(t *testing.T, rel string) string {
	t.Helper()

	b, err := os.ReadFile(filepath.Join(moduleRoot(t), rel))
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

func TestTheImageIsBuiltWithTheGoThatCITests(t *testing.T) {
	gomod := goDirectiveRe.FindStringSubmatch(readRoot(t, "go.mod"))
	if gomod == nil {
		t.Fatal("go.mod has no go line")
	}
	image := buildImageRe.FindStringSubmatch(readRoot(t, "Dockerfile"))
	if image == nil {
		t.Fatal("Dockerfile has no FROM golang:<version>-alpine build stage")
	}

	if !patchRe.MatchString(image[1]) {
		t.Errorf("Dockerfile builds with golang:%s-alpine, a tag that moves with every patch "+
			"release; pin it to a full version such as %s", image[1], gomod[1])
	}
	if image[1] != gomod[1] {
		t.Errorf("Dockerfile builds with Go %s but go.mod uses Go %s, and CI installs the go.mod "+
			"version: the image ships a toolchain no test ran against. Bump both together; a "+
			"Dependabot docker PR alone changes only the Dockerfile", image[1], gomod[1])
	}
}
