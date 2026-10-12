//go:build scaffold

package scaffold_test

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var bin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "scaffold-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bin = filepath.Join(dir, "scaffold")

	build := exec.Command("go", "build", "-o", bin, "..")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "building the tool:", err)
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}

	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

type result struct {
	code   int
	stderr string
}

func scaffold(t *testing.T, args ...string) result {
	t.Helper()

	cmd := exec.Command(bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()

	var exit *exec.ExitError
	switch {
	case err == nil:
		return result{0, stderr.String()}
	case errors.As(err, &exit):
		return result{exit.ExitCode(), stderr.String()}
	default:
		t.Fatalf("running the tool: %v", err)

		return result{}
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}

	return string(out)
}

func repoRoot(t *testing.T) string {
	t.Helper()

	return strings.TrimSpace(git(t, ".", "rev-parse", "--show-toplevel"))
}

func write(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeSource is a git repository that passes the -src check, small enough to say exactly
// which files should come out. extra files are committed along with the base set.
func fakeSource(t *testing.T, extra ...map[string]string) string {
	t.Helper()

	src := t.TempDir()
	git(t, src, "init", "-q")
	write(t, filepath.Join(src, "go.mod"), "module gin-boilerplate\n\ngo 1.26.6\n")
	write(t, filepath.Join(src, ".gitignore"), ".env\n")
	write(t, filepath.Join(src, "tracked.txt"), "tracked\n")
	write(t, filepath.Join(src, "deleted.txt"), "deleted\n")
	write(t, filepath.Join(src, "migrations", "embed.go"), "package migrations\n")
	write(t, filepath.Join(src, "tools", "scaffold", "main.go"), "package main\n")
	for _, files := range extra {
		for rel, content := range files {
			write(t, filepath.Join(src, rel), content)
		}
	}
	git(t, src, "add", ".")
	git(t, src, "commit", "-q", "-m", "init")

	if err := os.Remove(filepath.Join(src, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(src, "untracked.txt"), "untracked\n")
	write(t, filepath.Join(src, ".env"), "SECRET=1\n")

	return src
}

func filesUnder(t *testing.T, root string) []string {
	t.Helper()

	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			files = append(files, filepath.ToSlash(rel))
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(files)

	return files
}

func assertNotCreated(t *testing.T, out string) {
	t.Helper()

	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s exists after a refused run (stat err = %v): a half-made service is worse than none", out, err)
	}
}

func TestInvalidNamesAreRefused(t *testing.T) {
	src := fakeSource(t)

	for _, name := range []string{
		"",
		"Order",
		"order_service",
		"order.service",
		"order service",
		"1order",
		"-order",
		"order-",
		strings.Repeat("a", 64),
	} {
		out := filepath.Join(t.TempDir(), "svc")
		r := scaffold(t, "-src", src, "-name", name, "-out", out)

		if r.code != 2 {
			t.Errorf("-name %q: exit %d, want 2 (refused input). The name becomes a Kubernetes "+
				"object name, a MinIO bucket and a database name; MinIO rejects '_' and upper "+
				"case, Kubernetes rejects a leading digit or a trailing '-' and more than 63", name, r.code)
		}
		assertNotCreated(t, out)
	}
}

func TestValidNamesAreAccepted(t *testing.T) {
	src := fakeSource(t)

	for _, name := range []string{"a", "order-service", "svc2", "a" + strings.Repeat("b", 62)} {
		out := filepath.Join(t.TempDir(), "svc")
		if r := scaffold(t, "-src", src, "-name", name, "-out", out); r.code != 0 {
			t.Errorf("-name %q: exit %d, want 0\n%s", name, r.code, r.stderr)
		}
	}
}

func TestInvalidModulePathsAreRefused(t *testing.T) {
	src := fakeSource(t)

	for _, mod := range []string{"Order Service", "../order", "order/", "order//service"} {
		out := filepath.Join(t.TempDir(), "svc")
		r := scaffold(t, "-src", src, "-name", "order", "-module", mod, "-out", out)

		if r.code != 2 {
			t.Errorf("-module %q: exit %d, want 2 — it becomes the go.mod line and every import\n%s",
				mod, r.code, r.stderr)
		}
		assertNotCreated(t, out)
	}
}

func TestAModulePathWithAHostIsAccepted(t *testing.T) {
	out := filepath.Join(t.TempDir(), "svc")
	r := scaffold(t, "-src", fakeSource(t), "-name", "order", "-module", "github.com/someone/order", "-out", out)

	if r.code != 0 {
		t.Errorf("exit %d, want 0\n%s", r.code, r.stderr)
	}
}

func TestOutIsRequired(t *testing.T) {
	if r := scaffold(t, "-src", fakeSource(t), "-name", "order"); r.code != 2 {
		t.Errorf("no -out: exit %d, want 2", r.code)
	}
}

func TestAnExistingOutIsLeftAlone(t *testing.T) {
	out := t.TempDir()
	write(t, filepath.Join(out, "mine.txt"), "keep me\n")

	r := scaffold(t, "-src", fakeSource(t), "-name", "order", "-out", out)

	if r.code != 2 {
		t.Errorf("exit %d, want 2: writing into an existing directory mixes the new service "+
			"with whatever was there", r.code)
	}
	if got := filesUnder(t, out); !slices.Equal(got, []string{"mine.txt"}) {
		t.Errorf("existing directory now holds %v, want only mine.txt: a refused run must not "+
			"write, and must not clean up a directory it did not create", got)
	}
}

func TestASourceThatIsNotTheBoilerplateIsRefused(t *testing.T) {
	moduleSource := func(line string) string {
		dir := t.TempDir()
		git(t, dir, "init", "-q")
		write(t, filepath.Join(dir, "go.mod"), line)

		return dir
	}

	cases := map[string]string{
		"no go.mod":           t.TempDir(),
		"another module":      moduleSource("module order-service\n"),
		"same name as prefix": moduleSource("module gin-boilerplate-fork\n"),
		"directory not there": filepath.Join(t.TempDir(), "missing"),
	}
	for name, src := range cases {
		out := filepath.Join(t.TempDir(), "svc")
		r := scaffold(t, "-src", src, "-name", "order", "-out", out)

		if r.code != 2 {
			t.Errorf("%s: exit %d, want 2 — every rename later assumes the source is %s",
				name, r.code, "gin-boilerplate")
		}
		assertNotCreated(t, out)
	}
}

func TestTheWorkingTreeIsCopiedWithoutIgnoredFilesOrTheTool(t *testing.T) {
	out := filepath.Join(t.TempDir(), "svc")
	r := scaffold(t, "-src", fakeSource(t), "-name", "order", "-out", out)
	if r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.stderr)
	}

	want := []string{".gitignore", "go.mod", "migrations/000001_create_xxx_table.down.sql",
		"migrations/000001_create_xxx_table.up.sql", "migrations/embed.go", "tracked.txt", "untracked.txt"}
	if got := filesUnder(t, out); !slices.Equal(got, want) {
		t.Errorf("copied %v, want %v.\n"+
			".env is ignored and holds real credentials; tools/ is the scaffolder itself; "+
			"deleted.txt is still in the index but gone from the working tree; untracked.txt "+
			"is new work not yet added, and belongs in the copy", got, want)
	}
}

func TestACopyFailureRemovesTheHalfWrittenOutput(t *testing.T) {
	// The failure has to come after something is already written, or there is nothing to
	// clean up. git ls-files -co lists untracked files first and tracked ones after, in
	// order, so tracked.txt comes after .gitignore and go.mod have been copied.
	src := fakeSource(t)
	unreadable := filepath.Join(src, "tracked.txt")
	if err := os.Chmod(unreadable, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o644) })
	if _, err := os.ReadFile(unreadable); err == nil {
		t.Skip("running as a user that can read a mode-000 file (root?)")
	}

	out := filepath.Join(t.TempDir(), "svc")
	r := scaffold(t, "-src", src, "-name", "order", "-out", out)

	if r.code != 1 {
		t.Errorf("exit %d, want 1 (failure while running, not refused input)\n%s", r.code, r.stderr)
	}
	assertNotCreated(t, out)
}

// boilerplateFiles lists what the tool reads from the real repository: the working tree
// minus ignored files, files deleted but still indexed, and the tool itself.
func boilerplateFiles(t *testing.T, root string) []string {
	t.Helper()

	var files []string
	for _, rel := range strings.Split(git(t, root, "ls-files", "-z", "-co", "--exclude-standard"), "\x00") {
		if rel == "" || strings.HasPrefix(rel, "tools/") {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			continue
		}
		files = append(files, rel)
	}
	slices.Sort(files)

	return files
}

func scaffoldBoilerplate(t *testing.T) (root, out string) {
	t.Helper()

	root = repoRoot(t)
	out = filepath.Join(t.TempDir(), "svc")
	if r := scaffold(t, "-src", root, "-name", "order-service", "-out", out); r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.stderr)
	}

	return root, out
}

// touched reports whether the tool has a reason to change a file: a marker, a name to
// rename, a data identity, or a release to reset.
func touched(rel string, content []byte) bool {
	for _, trigger := range []string{"scaffold:", "gin-boilerplate", "Gin Boilerplate"} {
		if bytes.Contains(content, []byte(trigger)) {
			return true
		}
	}

	return slices.Contains([]string{
		".env.example", "deploy/configmap.yaml.example", "deploy/local/configmap.yaml",
		"internal/config/config.go", "README.md", "deploy/deployment.yaml",
	}, rel)
}

func TestUntouchedFilesAreCopiedByteForByte(t *testing.T) {
	root, out := scaffoldBoilerplate(t)

	for _, rel := range boilerplateFiles(t, root) {
		dst, err := os.ReadFile(filepath.Join(out, rel))
		switch {
		case exampleOwned(rel):
			if err == nil {
				t.Errorf("%s belongs to the example and was copied", rel)
			}

			continue
		case err != nil:
			t.Errorf("%s was not copied: %v", rel, err)

			continue
		}

		src, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		if !touched(rel, src) && !bytes.Equal(src, dst) {
			t.Errorf("%s has neither a marker nor anything to rename, but differs from its source", rel)
		}
	}

	for _, rel := range []string{".env", "tools"} {
		if _, err := os.Stat(filepath.Join(out, rel)); err == nil {
			t.Errorf("%s was copied", rel)
		}
	}
	if _, err := os.Stat(filepath.Join(out, ".env.docker")); err != nil {
		t.Errorf(".env.docker is tracked and was not copied: %v", err)
	}
}
