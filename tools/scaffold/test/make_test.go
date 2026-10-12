//go:build scaffold

package scaffold_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// makeScaffold runs the make target from the repository root, the way it is used. home
// replaces $HOME so that out=~/… lands in a temporary directory; the Go caches keep
// pointing at the real ones, or every run would download and compile from scratch.
func makeScaffold(t *testing.T, home string, args ...string) (int, string) {
	t.Helper()

	env := os.Environ()
	for _, key := range []string{"GOCACHE", "GOMODCACHE", "GOPATH"} {
		out, err := exec.Command("go", "env", key).Output()
		if err != nil {
			t.Fatalf("go env %s: %v", key, err)
		}
		env = append(env, key+"="+strings.TrimSpace(string(out)))
	}
	if home != "" {
		env = append(env, "HOME="+home)
	}

	cmd := exec.Command("make", append([]string{"-C", repoRoot(t), "scaffold"}, args...)...)
	cmd.Env = env
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	err := cmd.Run()

	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, output.String()
	case errors.As(err, &exit):
		return exit.ExitCode(), output.String()
	default:
		t.Fatalf("running make: %v", err)

		return 0, ""
	}
}

func TestMakeScaffoldWithoutArgumentsPrintsUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"name=order"}, {"out=/tmp/x"}} {
		code, output := makeScaffold(t, "", args...)

		if code == 0 {
			t.Errorf("make scaffold %v: exit 0, want a failure", args)
		}
		if !strings.Contains(output, "usage: make scaffold name=") {
			t.Errorf("make scaffold %v printed no usage:\n%s", args, output)
		}
	}
}

func TestMakeScaffoldExpandsATildeAgainstHome(t *testing.T) {
	home := t.TempDir()
	stray := filepath.Join(repoRoot(t), "~")
	t.Cleanup(func() { _ = os.RemoveAll(stray) })

	code, output := makeScaffold(t, home, "name=order-service", "out=~/svc")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, output)
	}

	if _, err := os.Stat(filepath.Join(home, "svc", "go.mod")); err != nil {
		t.Errorf("out=~/svc did not land in $HOME/svc: %v\n%s", err, output)
	}
	if _, err := os.Stat(stray); err == nil {
		t.Errorf("a directory named ~ was created in the repository: zsh does not expand ~ " +
			"after '=', and go run -C makes every relative path resolve inside tools/scaffold")
	}
}

func TestMakeScaffoldPassesTheModulePath(t *testing.T) {
	out := filepath.Join(t.TempDir(), "svc")

	code, output := makeScaffold(t, "", "name=order-service", "out="+out, "module=github.com/someone/order-service")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, output)
	}

	if first, _, _ := strings.Cut(read(t, filepath.Join(out, "go.mod")), "\n"); first != "module github.com/someone/order-service" {
		t.Errorf("go.mod starts with %q: module= was not passed through", first)
	}
}

func TestTheScaffolderItselfIsNotShippedToTheNewService(t *testing.T) {
	_, out := scaffoldBoilerplate(t)

	for _, rel := range []string{"make/dev.mk", ".github/workflows/ci.yml", "Makefile"} {
		content := read(t, filepath.Join(out, rel))
		for _, trace := range []string{"tools/scaffold", "test-scaffold", "scaffold"} {
			if strings.Contains(content, trace) {
				t.Errorf("%s still mentions %q: the new service has no tools/scaffold to run", rel, trace)
			}
		}
	}
}

// TestDroppedRegionsLeaveNoExtraBlankLines covers the files that carry markers: a region
// placed between two blank lines leaves both behind unless one of them is inside it.
func TestDroppedRegionsLeaveNoExtraBlankLines(t *testing.T) {
	root, out := scaffoldBoilerplate(t)

	for _, rel := range boilerplateFiles(t, root) {
		if strings.HasSuffix(rel, ".go") {
			continue // gofmt already collapses blank lines in Go
		}
		src := read(t, filepath.Join(root, rel))
		if !strings.Contains(src, "scaffold:") || exampleOwned(rel) {
			continue
		}
		dst := read(t, filepath.Join(out, rel))

		if strings.Contains(dst, "\n\n\n") && !strings.Contains(src, "\n\n\n") {
			t.Errorf("%s has two blank lines in a row where a region was dropped", rel)
		}
		if strings.HasSuffix(dst, "\n\n") && !strings.HasSuffix(src, "\n\n") {
			t.Errorf("%s ends with a blank line left over from a dropped region", rel)
		}
	}
}
