package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/module"
	"golang.org/x/tools/imports"
)

const sourceModule = "gin-boilerplate"

//go:embed placeholder/*.sql
var placeholder embed.FS

var nameRe = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`)

type options struct {
	src    string
	out    string
	name   string
	module string
}

func main() {
	var o options
	flag.StringVar(&o.src, "src", ".", "boilerplate checkout to copy from")
	flag.StringVar(&o.out, "out", "", "directory to create; must not exist")
	flag.StringVar(&o.name, "name", "", "service name, e.g. order-service")
	flag.StringVar(&o.module, "module", "", "Go module path (default: -name)")
	flag.Parse()
	if o.module == "" {
		o.module = o.name
	}
	if err := validate(o); err != nil {
		fmt.Fprintln(os.Stderr, "scaffold:", err)
		os.Exit(2)
	}
	if err := run(o); err != nil {
		_ = os.RemoveAll(o.out)
		fmt.Fprintln(os.Stderr, "scaffold:", err)
		os.Exit(1)
	}
}

func validate(o options) error {
	if !nameRe.MatchString(o.name) {
		return fmt.Errorf("-name %q: lowercase letters digits and '-', starting with a letter, at most 63", o.name)
	}
	if err := module.CheckImportPath(o.module); err != nil {
		return fmt.Errorf("-module: %w", err)
	}
	if o.out == "" {
		return errors.New("-out is required")
	}
	if _, err := os.Stat(o.out); err == nil {
		return fmt.Errorf("-out %s already exists", o.out)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	gomod, err := os.ReadFile(filepath.Join(o.src, "go.mod"))
	if err != nil {
		return fmt.Errorf("-src: %w", err)
	}
	if !strings.HasPrefix(string(gomod), "module "+sourceModule+"\n") {
		return fmt.Errorf("-src %s is not a %s checkout", o.src, sourceModule)
	}
	return nil
}

func run(o options) error {
	files, err := sourceFiles(o.src)
	if err != nil {
		return err
	}
	for _, rel := range files {
		if dropped(rel) {
			continue
		}
		if err := copyFile(o, rel); err != nil {
			return err
		}
	}
	return writePlaceholder(o.out)
}

func sourceFiles(src string) ([]string, error) {
	out, err := exec.CommandContext(context.Background(), "git", "-C", src, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	var files []string
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel == "" || strings.HasPrefix(rel, "tools/") {
			continue
		}
		files = append(files, rel)
	}
	return files, nil
}

func copyFile(o options, rel string) error {
	from := filepath.Join(o.src, rel)
	info, err := os.Stat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	to := filepath.Join(o.out, rel)
	data, err = transform(o, to, rel, data)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	return os.WriteFile(to, data, info.Mode().Perm())
}

func dropped(rel string) bool {
	switch {
	case strings.HasPrefix(rel, "internal/example/"):
		return true
	case filepath.Dir(rel) == "migrations" && strings.HasSuffix(rel, ".sql"):
		return true
	case rel == "cmd/server/test/scaffold_markers_test.go":
		return true
	}
	return false
}

func writePlaceholder(out string) error {
	entries, err := placeholder.ReadDir("placeholder")
	if err != nil {
		return err
	}
	for _, e := range entries {
		data, err := placeholder.ReadFile("placeholder/" + e.Name())
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(out, "migrations", e.Name()), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func transform(o options, to, rel string, data []byte) ([]byte, error) {
	out := data
	if bytes.Contains(data, []byte("scaffold:")) {
		leader := "#"
		if strings.HasSuffix(rel, ".go") {
			leader = "//"
		}
		var err error
		out, err = applyMarkers(data, leader)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", rel, err)
		}
	}
	marked := !bytes.Equal(out, data)
	out = rename(o, rel, out)
	if marked && strings.HasSuffix(rel, ".go") {
		var err error
		out, err = imports.Process(to, out, &imports.Options{Comments: true, TabIndent: true, TabWidth: 8})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", rel, err)
		}
	}

	return out, nil
}

var (
	identityFiles = []string{".env.example", "deploy/configmap.yaml.example", "deploy/local/configmap.yaml", "internal/config/config.go"}
	identityRe    = regexp.MustCompile(`\bboilerplate\b`)
	releaseRe     = regexp.MustCompile("Latest release: `v[0-9]+\\.[0-9]+\\.[0-9]+`")
	imageTagRe    = regexp.MustCompile(`(ghcr\.io/[^:\s]+):[0-9]+\.[0-9]+\.[0-9]+`)
)

func rename(o options, rel string, data []byte) []byte {
	s := string(data)
	s = strings.ReplaceAll(s, `"`+sourceModule+`/`, `"`+o.module+`/`)
	s = strings.ReplaceAll(s, "module "+sourceModule+"\n", "module "+o.module+"\n")
	s = strings.ReplaceAll(s, "prefix("+sourceModule+")", "prefix("+o.module+")")
	s = strings.ReplaceAll(s, sourceModule, o.name)
	s = strings.ReplaceAll(s, "Gin Boilerplate", title(o.name))
	if slices.Contains(identityFiles, rel) {
		s = identityRe.ReplaceAllString(s, o.name)
	}
	switch rel {
	case "README.md":
		s = releaseRe.ReplaceAllString(s, "Latest release: `v0.1.0`")
	case "deploy/deployment.yaml":
		s = imageTagRe.ReplaceAllString(s, "${1}:0.1.0")
	}
	return []byte(s)
}
func title(name string) string {
	words := strings.Split(name, "-")
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

func applyMarkers(data []byte, leader string) ([]byte, error) {
	begin := leader + " scaffold:drop-begin"
	end := leader + " scaffold:drop-end"
	keep := leader + " scaffold:keep "

	var out bytes.Buffer
	openedAt := 0
	for i, line := range strings.SplitAfter(string(data), "\n") {
		n := i + 1
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == begin:
			if openedAt != 0 {
				return nil, fmt.Errorf("line %d: drop begin inside the region opened at line %d", n, openedAt)
			}
			openedAt = n
		case trimmed == end:
			if openedAt == 0 {
				return nil, fmt.Errorf("line %d: drop-end without a drop-begin", n)
			}
			openedAt = 0
		case openedAt != 0:
		case strings.HasPrefix(trimmed, keep):
			indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			out.WriteString(indent + strings.TrimPrefix(trimmed, keep) + "\n")
		default:
			out.WriteString(line)
		}
	}

	if openedAt != 0 {
		return nil, fmt.Errorf("line %d: drop-begin is never closed", openedAt)
	}

	return out.Bytes(), nil
}
