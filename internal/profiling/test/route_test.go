package profiling_test

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	. "gin-boilerplate/internal/profiling"
)

const indexMarker = "Types of profiles available"

var prefixIndependent = []string{
	"allocs", "block", "goroutine", "heap", "mutex", "threadcreate",
}

func mounted(t *testing.T, prefix string) *gin.Engine {
	t.Helper()

	h := NewHandler()
	if prefix == "" {
		prefix = h.Prefix()
	}

	engine := gin.New()
	h.RegisterRoutes(engine.Group(prefix))

	return engine
}

type reply struct {
	status int
	body   string
}

func get(t *testing.T, engine *gin.Engine, target string) reply {
	t.Helper()

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))

	return reply{status: rec.Code, body: rec.Body.String()}
}

var hrefPattern = regexp.MustCompile(`href=['"]([^'"]+)['"]`)

// advertised reads the profile names off the index page the runtime renders, so a Go release
// that adds a profile fails this package instead of shipping a dead link.
func advertised(t *testing.T, page string) []string {
	t.Helper()

	seen := make(map[string]struct{})
	names := make([]string, 0, len(prefixIndependent))

	for _, m := range hrefPattern.FindAllStringSubmatch(page, -1) {
		ref, err := url.Parse(m[1])
		if err != nil {
			t.Fatalf("index page carries an unparseable href %q: %v", m[1], err)
		}
		if ref.Path == "" {
			continue
		}
		if _, dup := seen[ref.Path]; dup {
			continue
		}
		seen[ref.Path] = struct{}{}
		names = append(names, ref.Path)
	}

	if len(names) == 0 {
		t.Fatalf("no href on the index page: %s", page)
	}

	return names
}

// query keeps the two profiles that record over a window short enough for a test. Their own
// defaults are 30s for profile and 1s for trace.
func query(name string) string {
	if name == "profile" || name == "trace" {
		return "seconds=1"
	}

	return "debug=1"
}

func TestEveryProfileTheIndexAdvertisesIsRouted(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := mounted(t, "")

	page := get(t, engine, "/debug/pprof/")
	if page.status != http.StatusOK {
		t.Fatalf("GET /debug/pprof/ = %d, want %d", page.status, http.StatusOK)
	}

	for _, name := range advertised(t, page.body) {
		t.Run(name, func(t *testing.T) {
			got := get(t, engine, "/debug/pprof/"+name+"?"+query(name))

			if got.status != http.StatusOK {
				t.Fatalf("GET /debug/pprof/%s = %d, want %d: the index page links to it, so an "+
					"unrouted profile is a dead link on a page the runtime writes and this "+
					"repository cannot edit", name, got.status, http.StatusOK)
			}
			if strings.Contains(got.body, indexMarker) {
				t.Errorf("GET /debug/pprof/%s answered with the index page instead of a profile: "+
					"pprof.Index renders it again whenever it cannot cut the profile name out of "+
					"the path, and go tool pprof receives HTML", name)
			}
		})
	}
}

func TestProfilesDoNotDependOnTheMountPrefix(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := mounted(t, "/admin/pprof")

	for _, name := range prefixIndependent {
		got := get(t, engine, "/admin/pprof/"+name+"?debug=1")

		if got.status != http.StatusOK {
			t.Errorf("GET /admin/pprof/%s = %d, want %d", name, got.status, http.StatusOK)

			continue
		}
		if strings.Contains(got.body, indexMarker) {
			t.Errorf("GET /admin/pprof/%s served the index page: the route runs pprof.Index, "+
				"which strips the literal /debug/pprof/ and falls through to the index when the "+
				"prefix is anything else — pprof.Handler(%q) never reads the path at all",
				name, name)
		}
	}
}

func TestTheIndexLinksResolveInsideItsOwnPrefix(t *testing.T) {
	gin.SetMode(gin.TestMode)

	srv := httptest.NewServer(mounted(t, ""))
	t.Cleanup(srv.Close)

	res, err := srv.Client().Get(srv.URL + "/debug/pprof")
	if err != nil {
		t.Fatalf("GET /debug/pprof: %v", err)
	}
	page, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if err != nil {
		t.Fatalf("read index page: %v", err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /debug/pprof = %d, want %d", res.StatusCode, http.StatusOK)
	}

	// Every href on the page is relative and carries no leading slash, so the URL the client
	// settled on after redirects is what they resolve against.
	settled := res.Request.URL
	if !strings.HasSuffix(settled.Path, "/") {
		t.Fatalf("the index settled at %s: gin redirected the trailing slash away, so the "+
			"relative href heap resolves to /debug/heap and every link on the page 404s — "+
			"register the index as \"/\", not as \"\" the way metrics does", settled.Path)
	}

	for _, name := range advertised(t, string(page)) {
		abs := settled.ResolveReference(&url.URL{Path: name})
		if !strings.HasPrefix(abs.Path, "/debug/pprof/") {
			t.Errorf("href %q resolves to %s, want a path under /debug/pprof/", name, abs.Path)
		}
	}
}

func TestTheCPUProfileOutlivesTheServersWriteTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		writeTimeout = time.Second
		seconds      = 2 * time.Second
	)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	// newServer hands the admin listener the same HttpConfig as the public one, where
	// WriteTimeout is shorter than a ?seconds=30 profile.
	srv := &http.Server{
		Handler:           mounted(t, ""),
		ReadHeaderTimeout: time.Second,
		WriteTimeout:      writeTimeout,
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	start := time.Now()
	res, err := (&http.Client{Timeout: 30 * time.Second}).
		Get("http://" + ln.Addr().String() + "/debug/pprof/profile?seconds=2")
	if err != nil {
		t.Fatalf("no response after %v: %v", time.Since(start).Round(time.Millisecond), err)
	}
	body, readErr := io.ReadAll(res.Body)
	_ = res.Body.Close()
	elapsed := time.Since(start)

	if res.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want %d: %s", res.StatusCode, http.StatusOK, body)
	}
	if readErr != nil {
		t.Errorf("body cut short after %v with a %v WriteTimeout (%v): pprof extends the write "+
			"deadline through http.NewResponseController, which needs a ResponseWriter that "+
			"unwraps to the connection — something in front of the handler no longer does",
			elapsed.Round(time.Millisecond), writeTimeout, readErr)
	}
	if elapsed < seconds {
		t.Errorf("returned after %v, want at least %v: the seconds parameter was not honoured",
			elapsed.Round(time.Millisecond), seconds)
	}
	if len(body) == 0 {
		t.Error("empty body: the response arrived with no profile in it")
	}
}
