package config_test

import (
	"bufio"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	. "gin-boilerplate/internal/config"
)

func tagged(t *testing.T, typ reflect.Type) []string {
	t.Helper()

	var keys []string
	for i := range typ.NumField() {
		f := typ.Field(i)
		if f.Type.Kind() == reflect.Struct && f.Tag.Get("mapstructure") == "" {
			keys = append(keys, tagged(t, f.Type)...)

			continue
		}
		if key := f.Tag.Get("mapstructure"); key != "" {
			keys = append(keys, key)
		}
	}

	return keys
}

func exampleKeys(t *testing.T) []string {
	t.Helper()

	root := moduleRoot(t)
	f, err := os.Open(filepath.Join(root, ".env.example"))
	if err != nil {
		t.Fatalf("open .env.example: %v", err)
	}
	defer func() { _ = f.Close() }()

	var keys []string
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, _, found := strings.Cut(line, "=")
		if !found {
			t.Errorf("line without an =: %q", line)

			continue
		}
		keys = append(keys, strings.TrimSpace(key))
	}
	if err := s.Err(); err != nil {
		t.Fatalf("scan .env.example: %v", err)
	}

	return keys
}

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

func TestEveryConfigKeyIsInEnvExample(t *testing.T) {
	example := exampleKeys(t)

	for _, key := range tagged(t, reflect.TypeFor[Config]()) {
		if !slices.Contains(example, key) {
			t.Errorf("%s is read from the environment but missing from .env.example: "+
				"the file is the only place anyone learns the name, and nothing else reads it",
				key)
		}
	}
}

func TestEnvExampleHasNoKeyNobodyReads(t *testing.T) {
	declared := tagged(t, reflect.TypeFor[Config]())

	for _, key := range exampleKeys(t) {
		if !slices.Contains(declared, key) {
			t.Errorf("%s is in .env.example but no mapstructure tag claims it: either it was "+
				"renamed on one side only, or it stopped being a setting and the file still "+
				"advertises it", key)
		}
	}
}

func TestEnvExampleDeclaresEachKeyOnce(t *testing.T) {
	seen := make(map[string]int)
	for _, key := range exampleKeys(t) {
		seen[key]++
	}

	for key, n := range seen {
		if n > 1 {
			t.Errorf("%s appears %d times in .env.example; the last value silently wins", key, n)
		}
	}
}
