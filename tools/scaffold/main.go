package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/mod/module"
)

const sourceModule = "gin-boilerplate"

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
		if err := copyFile(o.src, o.out, rel); err != nil {
			return err
		}
	}
	return nil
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

func copyFile(src, out, rel string) error {
	from := filepath.Join(src, rel)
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
	to := filepath.Join(out, rel)
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	return os.WriteFile(to, data, info.Mode().Perm())
}
