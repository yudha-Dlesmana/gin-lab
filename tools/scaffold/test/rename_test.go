//go:build scaffold

package scaffold_test

import (
	"bufio"
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func scaffoldBoilerplateAs(t *testing.T, args ...string) string {
	t.Helper()

	out := filepath.Join(t.TempDir(), "svc")
	all := append([]string{"-src", repoRoot(t), "-out", out}, args...)
	if r := scaffold(t, all...); r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.stderr)
	}

	return out
}

func read(t *testing.T, path string) string {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

func envValue(t *testing.T, content, key string) string {
	t.Helper()

	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), key+"="); ok {
			return v
		}
	}
	t.Errorf("%s is missing", key)

	return ""
}

func yamlValue(t *testing.T, content, key string) string {
	t.Helper()

	m := regexp.MustCompile(`(?m)^\s+` + key + `:\s*"([^"]*)"`).FindStringSubmatch(content)
	if m == nil {
		t.Errorf("%s is missing", key)

		return ""
	}

	return m[1]
}

func TestNoBoilerplateNameIsLeft(t *testing.T) {
	out := scaffoldBoilerplateAs(t, "-name", "order-service")

	err := filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(out, p)
		for _, old := range []string{"gin-boilerplate", "Gin Boilerplate"} {
			if n := bytes.Count(content, []byte(old)); n > 0 {
				t.Errorf("%s still contains %q %d times", rel, old, n)
			}
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestImportsTakeTheModulePathAndEverythingElseTheName(t *testing.T) {
	const (
		name = "order-service"
		mod  = "github.com/someone/order-service"
	)
	out := scaffoldBoilerplateAs(t, "-name", name, "-module", mod)

	if first, _, _ := strings.Cut(read(t, filepath.Join(out, "go.mod")), "\n"); first != "module "+mod {
		t.Errorf("go.mod starts with %q, want %q", first, "module "+mod)
	}
	if !strings.Contains(read(t, filepath.Join(out, ".golangci.yml")), "prefix("+mod+")") {
		t.Errorf(".golangci.yml has no prefix(%s): gci would sort the service's own imports "+
			"in with the third-party ones and lint would fail", mod)
	}

	bareImport := regexp.MustCompile(`"` + name + `/`)
	err := filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
			return err
		}
		if bareImport.MatchString(read(t, p)) {
			rel, _ := filepath.Rel(out, p)
			t.Errorf("%s imports %q: the module is %s, so this import cannot resolve", rel, name+"/…", mod)
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for rel, want := range map[string]string{
		"kind.yaml":                 "name: " + name,
		"make/k8s.mk":               "CLUSTER := " + name,
		"make/docker.mk":            "IMAGE := " + name,
		"deploy/service.yaml":       "name: " + name,
		"internal/config/config.go": `vi.SetDefault("SERVICE_NAME", "` + name + `")`,
	} {
		if !strings.Contains(read(t, filepath.Join(out, rel)), want) {
			t.Errorf("%s does not contain %q: Kubernetes objects, the cluster and the image "+
				"are named after the service, not after its Go module", rel, want)
		}
	}

	goIn(t, out, "build", "./...")
}

func TestDataIdentitiesFollowTheName(t *testing.T) {
	out := scaffoldBoilerplateAs(t, "-name", "order-service")

	want := map[string]string{
		"POSTGRES_NAME":     "order-service",
		"RABBITMQ_EXCHANGE": "order-service.events",
		"RABBITMQ_QUEUE":    "order-service",
		"MINIO_BUCKET":      "order-service",
		"AUTH_AUDIENCE":     "order-service",
	}
	env := read(t, filepath.Join(out, ".env.example"))
	for key, v := range want {
		if got := envValue(t, env, key); got != v {
			t.Errorf(".env.example %s = %q, want %q: two services sharing a broker or a bucket "+
				"under the same name consume each other's messages and overwrite each other's objects",
				key, got, v)
		}
	}

	cm := read(t, filepath.Join(out, "deploy", "configmap.yaml.example"))
	for _, key := range []string{"POSTGRES_NAME", "RABBITMQ_EXCHANGE", "RABBITMQ_QUEUE", "MINIO_BUCKET"} {
		if got := yamlValue(t, cm, key); got != want[key] {
			t.Errorf("configmap.yaml.example %s = %q, want %q", key, got, want[key])
		}
	}
	if got := yamlValue(t, read(t, filepath.Join(out, "deploy", "local", "configmap.yaml")), "POSTGRES_NAME"); got != want["POSTGRES_NAME"] {
		t.Errorf("deploy/local/configmap.yaml POSTGRES_NAME = %q, want %q", got, want["POSTGRES_NAME"])
	}
	if !strings.Contains(read(t, filepath.Join(out, "internal", "config", "config.go")),
		`vi.SetDefault("POSTGRES_NAME", "order-service")`) {
		t.Error("config.go still defaults POSTGRES_NAME to the boilerplate's database")
	}
}

func TestTheWordBoilerplateOutsideTheIdentityFilesIsLeftAlone(t *testing.T) {
	src := fakeSource(t, map[string]string{
		"README.md":                 "# Gin Boilerplate\n\nA boilerplate for services.\n",
		".env.example":              "POSTGRES_NAME=boilerplate\nRABBITMQ_EXCHANGE=boilerplate.events\nOTHER=myboilerplate\n",
		"internal/config/config.go": "package config\n\nconst db = \"boilerplate\"\n",
		"internal/other/other.go":   "package other\n\nconst fixture = \"boilerplate\"\n",
	})
	out := filepath.Join(t.TempDir(), "svc")
	if r := scaffold(t, "-src", src, "-name", "order", "-out", out); r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.stderr)
	}

	for rel, want := range map[string]string{
		"README.md":                 "# Order\n\nA boilerplate for services.\n",
		".env.example":              "POSTGRES_NAME=order\nRABBITMQ_EXCHANGE=order.events\nOTHER=myboilerplate\n",
		"internal/config/config.go": "package config\n\nconst db = \"order\"\n",
		"internal/other/other.go":   "package other\n\nconst fixture = \"boilerplate\"\n",
	} {
		if got := read(t, filepath.Join(out, rel)); got != want {
			t.Errorf("%s =\n%q\nwant\n%q", rel, got, want)
		}
	}
}

// releaseFromREADME reads the version the way .github/workflows/image.yml does:
// grep -m1 'Latest release:' README.md | cut -d '`' -f2
func releaseFromREADME(readme string) string {
	for line := range strings.SplitSeq(readme, "\n") {
		if strings.Contains(line, "Latest release:") {
			fields := strings.Split(line, "`")
			if len(fields) < 2 {
				return ""
			}

			return fields[1]
		}
	}

	return ""
}

func TestTheReleaseStartsOver(t *testing.T) {
	out := scaffoldBoilerplateAs(t, "-name", "order-service")

	readme := read(t, filepath.Join(out, "README.md"))
	if got := releaseFromREADME(readme); got != "v0.1.0" {
		t.Errorf("README release = %q, want v0.1.0: image.yml compares this line with the pushed "+
			"tag and stops the release when they differ, so the new service's first tag would fail", got)
	}
	if line := regexp.MustCompile("Latest release: `[^`]*`").FindString(readme); line != "Latest release: `v0.1.0`" {
		t.Errorf("README release line = %q, want %q", line, "Latest release: `v0.1.0`")
	}

	images := regexp.MustCompile(`(?m)^\s+image:\s*(\S+)`).FindAllStringSubmatch(read(t, filepath.Join(out, "deploy", "deployment.yaml")), -1)
	if len(images) == 0 {
		t.Fatal("deployment.yaml has no image lines")
	}
	for _, m := range images {
		if m[1] != "ghcr.io/yudha-dlesmana/order-service:0.1.0" {
			t.Errorf("deployment image = %s, want ghcr.io/yudha-dlesmana/order-service:0.1.0 — "+
				"the boilerplate's tag does not exist under the new name", m[1])
		}
	}
}

func TestTheTitleIsTheNameInWords(t *testing.T) {
	for name, want := range map[string]string{
		"order-service":    "Order Service",
		"order-service-v2": "Order Service V2",
		"svc2":             "Svc2",
		"a":                "A",
	} {
		src := fakeSource(t, map[string]string{"README.md": "# Gin Boilerplate\n"})
		out := filepath.Join(t.TempDir(), "svc")
		if r := scaffold(t, "-src", src, "-name", name, "-out", out); r.code != 0 {
			t.Fatalf("-name %s: exit %d\n%s", name, r.code, r.stderr)
		}
		if got := read(t, filepath.Join(out, "README.md")); got != "# "+want+"\n" {
			t.Errorf("-name %s: README title = %q, want %q", name, got, "# "+want+"\n")
		}
	}
}

func TestTheSwaggerTitleMatchesTheGeneratedDocs(t *testing.T) {
	out := scaffoldBoilerplateAs(t, "-name", "order-service")

	const want = "Order Service API"
	if !regexp.MustCompile(`(?m)^// @title\s+` + want + `$`).MatchString(read(t, filepath.Join(out, "cmd", "server", "main.go"))) {
		t.Errorf("cmd/server/main.go @title is not %q", want)
	}
	for _, rel := range []string{"docs/docs.go", "docs/swagger.json", "docs/swagger.yaml"} {
		if !strings.Contains(read(t, filepath.Join(out, rel)), want) {
			t.Errorf("%s does not carry %q: make docs-check regenerates it from @title and fails "+
				"on any difference", rel, want)
		}
	}
}
