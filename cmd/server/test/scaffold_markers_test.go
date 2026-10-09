package server_test

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	// mentionRe finds every line that looks like it means a marker, so a near miss such as a
	// space after the colon is reported instead of being copied into the new service as an
	// ordinary comment.
	mentionRe = regexp.MustCompile(`scaffold:\s*[a-z]`)

	dropRe = regexp.MustCompile(`^\s*(//|#) scaffold:(drop-begin|drop-end)$`)
	keepRe = regexp.MustCompile(`^\s*(//|#) scaffold:(keep) \S`)
)

// markerSkipDirs leaves out tools/, a separate module whose own source has to spell the
// markers out to find them.
var markerSkipDirs = []string{".git", "tmp", "bin", "vendor", "node_modules", "tools"}

type markerProblem struct {
	at  string
	why string
}

func checkMarkers(rel string, content []byte) []markerProblem {
	var (
		problems []markerProblem
		openedAt int
	)

	// A marker has to be a comment in its own file, or the file stops parsing before the
	// tool ever runs: "//" in .env is a line without "=", and in YAML it is not a key.
	leader := "#"
	if strings.HasSuffix(rel, ".go") {
		leader = "//"
	}

	sc := bufio.NewScanner(bytes.NewReader(content))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if !mentionRe.MatchString(line) {
			continue
		}
		at := fmt.Sprintf("%s:%d", rel, n)

		m := keepRe.FindStringSubmatch(line)
		if m == nil {
			m = dropRe.FindStringSubmatch(line)
		}
		if m == nil {
			problems = append(problems, markerProblem{at, fmt.Sprintf("malformed marker %q", strings.TrimSpace(line))})

			continue
		}
		if m[1] != leader {
			problems = append(problems, markerProblem{at, fmt.Sprintf("marker starts with %s, but a comment in this file starts with %s", m[1], leader)})

			continue
		}
		if m[2] == "keep" {
			continue
		}

		switch m[2] {
		case "drop-begin":
			if openedAt != 0 {
				problems = append(problems, markerProblem{at, fmt.Sprintf("begin inside the region opened at line %d", openedAt)})
			}
			openedAt = n
		case "drop-end":
			if openedAt == 0 {
				problems = append(problems, markerProblem{at, "end without a begin"})
			}
			openedAt = 0
		}
	}
	if openedAt != 0 {
		problems = append(problems, markerProblem{fmt.Sprintf("%s:%d", rel, openedAt), "begin is never closed"})
	}

	return problems
}

func TestScaffoldMarkersAreWellFormed(t *testing.T) {
	root := moduleRoot(t)

	var problems []markerProblem
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && slices.Contains(markerSkipDirs, d.Name()) {
				return filepath.SkipDir
			}

			return nil
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.IndexByte(content, 0) >= 0 {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		problems = append(problems, checkMarkers(rel, content)...)

		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}

	for _, p := range problems {
		t.Errorf("%s: %s", p.at, p.why)
	}
	if len(problems) > 0 {
		t.Logf("the scaffolding tool removes only exact %[1]sdrop-begin … %[1]sdrop-end regions "+
			"(`#` instead of `//` in env and yaml files) and uncomments %[1]skeep lines; anything "+
			"else travels into the new service unchanged", "// scaffold:")
	}
}

func TestMarkerCheckerCatchesEachMistake(t *testing.T) {
	const (
		begin = "// scaffold:" + "drop-begin"
		end   = "// scaffold:" + "drop-end"
	)

	cases := map[string]struct {
		file string
		src  string
		want string
	}{
		"space after the colon":     {".env.example", "# scaffold: " + "drop-begin\nX=1\n# scaffold:" + "drop-end\n", "malformed"},
		"unknown verb":              {"a.go", "// scaffold:" + "remove\n", "malformed"},
		"trailing text":             {"a.go", begin + " settlement\n" + end + "\n", "malformed"},
		"never closed":              {"a.go", begin + "\nx := 1\n", "never closed"},
		"end without begin":         {"a.go", "x := 1\n" + end + "\n", "without a begin"},
		"nested":                    {"a.go", begin + "\n" + begin + "\n" + end + "\n", "inside the region"},
		"slashes in env":            {".env.example", begin + "\nX=1\n" + end + "\n", "starts with //"},
		"slashes in yaml":           {"configmap.yaml", "  " + begin + "\n  X: \"\"\n  " + end + "\n", "starts with //"},
		"hash in go":                {"a.go", "\t# scaffold:" + "drop-begin\n\t# scaffold:" + "drop-end\n", "starts with #"},
		"keep with slashes in yaml": {"configmap.yaml", "  // scaffold:" + "keep X: \"\"\n", "starts with //"},
	}
	for name, tc := range cases {
		problems := checkMarkers(tc.file, []byte(tc.src))
		found := slices.ContainsFunc(problems, func(p markerProblem) bool { return strings.Contains(p.why, tc.want) })
		if !found {
			t.Errorf("%s: problems = %v, want one containing %q", name, problems, tc.want)
		}
	}

	valid := map[string]string{
		"a.go":           begin + "\nx := 1\n" + end + "\n\t// scaffold:" + "keep \"Outbound\": \"reason\",\n",
		".env.example":   "# scaffold:" + "drop-begin\nX=1\n# scaffold:" + "drop-end\n",
		"configmap.yaml": "  # scaffold:" + "drop-begin\n  X: \"\"\n  # scaffold:" + "drop-end\n",
	}
	for file, src := range valid {
		if problems := checkMarkers(file, []byte(src)); len(problems) > 0 {
			t.Errorf("%s: well-formed markers reported: %v", file, problems)
		}
	}
}
