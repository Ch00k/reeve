package main

import (
	"bytes"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// styles is a path of the web mode that needs neither tmux nor an agent.
const styles = "/static/style.css"

// request sends a request to a local web mode of its own, after change has
// changed it.
func request(t *testing.T, method, path string, change func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, nil)
	r.Host = "127.0.0.1:7433"
	if change != nil {
		change(r)
	}
	w := httptest.NewRecorder()
	localWeb(&snapshots{}, nil, nil, nil).ServeHTTP(w, r)
	return w
}

// TestWebAddress listens on loopback only with -local, and needs that or -url.
func TestWebAddress(t *testing.T) {
	for arguments, want := range map[string]string{
		"-local":                                                 "127.0.0.1:7433",
		"-local -listen 127.0.0.2:8000":                          "127.0.0.2:8000",
		"-local -listen [::1]:8000":                              "[::1]:8000",
		"-url https://agents.example.com":                        "127.0.0.1:7433",
		"-url https://agents.example.com -listen 192.0.2.1:8000": "192.0.2.1:8000",
		"-url http://agents.example.com":                         "error: must start with https://",
		"-url agents.example.com":                                "error: must start with https://",
		"-local -url https://agents.example.com":                 "error: either -local or -url",
		"-url= -listen 127.0.0.1:8000":                           "error: either -local or -url",
		"":                                                       "error: reeve web -local",
		"-listen 127.0.0.1:8000":                                 "error: reeve web -local",
		"-local -listen :8000":                                   "error: loopback",
		"-local -listen 0.0.0.0:8000":                            "error: loopback",
		"-local -listen [::]:8000":                               "error: loopback",
		"-local -listen 192.0.2.10:8000":                         "error: loopback",
		"-local -listen 127.0.0.1":                               "error: missing port",
		"-local false":                                           `error: unexpected argument "false"`,
	} {
		settings, err := parseWebSettings(strings.Fields(arguments))
		address := settings.address
		if message, failed := strings.CutPrefix(want, "error: "); failed {
			if err == nil || !strings.Contains(err.Error(), message) {
				t.Errorf("%q: address %v, error %v, want %q", arguments, address, err, message)
			}
		} else if err != nil || address.String() != want {
			t.Errorf("%q: address %v, error %v, want %s", arguments, address, err, want)
		}
	}

	settings, err := parseWebSettings([]string{"-local", "-listen", "localhost:8000"})
	address := settings.address
	if err != nil || !address.IP.IsLoopback() {
		t.Errorf("localhost: address %v, error %v", address, err)
	}
}

// TestStartSettings has a command of its own for one agent, and the default for
// the other.
func TestStartSettings(t *testing.T) {
	settings, err := parseWebSettings([]string{"-local", "-codex", "codex -p parts"})
	if err != nil {
		t.Fatal(err)
	}
	if got := settings.commands.of("codex"); got != "codex -p parts" {
		t.Errorf("Codex: %q", got)
	}
	if got := settings.commands.of("claude"); got != "claude" {
		t.Errorf("Claude Code: %q", got)
	}
}

// TestWebHost answers only a Host header that names this computer.
func TestWebHost(t *testing.T) {
	for host, want := range map[string]int{
		"localhost":                  http.StatusOK,
		"LOCALHOST:7433":             http.StatusOK,
		"127.0.0.1":                  http.StatusOK,
		"127.8.9.10:8000":            http.StatusOK,
		"[::1]:7433":                 http.StatusOK,
		"":                           http.StatusForbidden,
		"example.com":                http.StatusForbidden,
		"example.com:7433":           http.StatusForbidden,
		"localhost.example.com":      http.StatusForbidden,
		"127.0.0.1.example.com:7433": http.StatusForbidden,
		"localhost:7433@example.com": http.StatusForbidden,
		"0.0.0.0:7433":               http.StatusForbidden,
		"192.0.2.10":                 http.StatusForbidden,
		"[2001:db8::1]:7433":         http.StatusForbidden,
	} {
		w := request(t, "GET", styles, func(r *http.Request) { r.Host = host })
		if w.Code != want {
			t.Errorf("host %q: status %d, want %d", host, w.Code, want)
		}
	}
}

// TestWebProxy refuses a request that a proxy has passed on.
func TestWebProxy(t *testing.T) {
	for _, name := range []string{"Forwarded", "Via", "X-Forwarded-For", "X-Forwarded-Host", "x-forwarded-proto", "X-Real-IP"} {
		w := request(t, "GET", styles, func(r *http.Request) { r.Header.Set(name, "") })
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: status %d", name, w.Code)
		}
	}
}

// TestWebForeignOrigin refuses a change that another site asks for, also one
// on another port of this computer. A change from the page itself gets
// through to its route, which none has here.
func TestWebForeignOrigin(t *testing.T) {
	for _, test := range []struct {
		name, value string
		want        int
	}{
		{"Origin", "https://example.com", http.StatusForbidden},
		{"Origin", "http://127.0.0.1:3000", http.StatusForbidden},
		{"Origin", "null", http.StatusForbidden},
		{"Sec-Fetch-Site", "cross-site", http.StatusForbidden},
		{"Sec-Fetch-Site", "same-site", http.StatusForbidden},
		{"Origin", "http://127.0.0.1:7433", http.StatusMethodNotAllowed},
		{"Sec-Fetch-Site", "same-origin", http.StatusMethodNotAllowed},
	} {
		w := request(t, "POST", "/", func(r *http.Request) { r.Header.Set(test.name, test.value) })
		if w.Code != test.want {
			t.Errorf("%s %s: status %d, want %d", test.name, test.value, w.Code, test.want)
		}
	}
}

// TestWebHeaders protects every answer, also a refusal and a missing page,
// against caches, frames, and foreign or inline scripts. Only the fonts may be in a
// cache.
func TestWebHeaders(t *testing.T) {
	foreign := func(r *http.Request) { r.Host = "example.com" }
	for _, w := range []*httptest.ResponseRecorder{
		request(t, "GET", styles, nil),
		request(t, "GET", styles, foreign),
		request(t, "GET", "/missing", nil),
		request(t, "GET", "/static/missing.css", nil),
		request(t, "POST", "/", nil),
	} {
		header := w.Result().Header
		policy := header.Get("Content-Security-Policy")
		if !strings.Contains(policy, "default-src 'self'") || !strings.Contains(policy, "frame-ancestors 'none'") ||
			strings.Contains(policy, "unsafe") {
			t.Errorf("status %d: policy %q", w.Code, policy)
		}
		if header.Get("X-Frame-Options") != "DENY" || header.Get("Cache-Control") != "no-store" ||
			header.Get("Referrer-Policy") != "same-origin" {
			t.Errorf("status %d: headers %v", w.Code, header)
		}
	}
}

// TestWebStaticFiles serves the static files and nothing beside them, and lets
// browsers keep the fonts for a week. The names and contents of the files don't tell
// which program this is, and neither do the names of the templates.
func TestWebStaticFiles(t *testing.T) {
	if w := request(t, "GET", styles, nil); !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") {
		t.Errorf("styles have the type %q", w.Header().Get("Content-Type"))
	}
	font := request(t, "GET", "/static/iosevka-fixed-regular.woff2", nil)
	if font.Code != http.StatusOK || font.Header().Get("Content-Type") != "font/woff2" ||
		font.Header().Get("Cache-Control") != "max-age=604800" {
		t.Errorf("a font has the status %d and the headers %v", font.Code, font.Header())
	}
	for _, path := range []string{"/static/", "/static/..%2ftemplates%2fsessions.html", "/static/missing.css"} {
		if w := request(t, "GET", path, nil); w.Code == http.StatusOK {
			t.Errorf("%s: status %d", path, w.Code)
		}
	}

	err := fs.WalkDir(webFiles, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		var content []byte
		if strings.HasPrefix(path, "web/static/") {
			if content, err = fs.ReadFile(webFiles, path); err != nil {
				return err
			}
		}
		if strings.Contains(strings.ToLower(path+string(content)), "reeve") {
			t.Errorf("%s names the program", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestLogPrograms logs the path of an installed program and names a missing one.
func TestLogPrograms(t *testing.T) {
	installClaude(t, "exit 1")
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)

	logPrograms()
	for _, want := range []string{
		"found claude: " + filepath.Join(os.Getenv("PATH"), "claude"), `"tmux": executable file not found`,
		`"codex": executable file not found`,
	} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("missing %q in %s", want, logged.String())
		}
	}
}
