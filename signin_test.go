package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
)

// testWeb is a public web mode, and the browser of one person who uses it.
type testWeb struct {
	handler http.Handler
	address *url.URL
	// cookie is what the browser has after a sign-in.
	cookie *http.Cookie
}

func startPublicWeb(t *testing.T, address string) *testWeb {
	t.Helper()
	parsed, err := parsePublicAddress(address)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := publicWeb(parsed, &snapshots{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &testWeb{handler: handler, address: parsed}
}

// request sends a request as the proxy passes it on, after change has changed it.
func (w *testWeb) request(method, path, body string, change func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = w.address.Host
	r.Header.Set("X-Forwarded-For", "192.0.2.10")
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("Via", "1.1 proxy")
	r.Header.Set("Origin", w.address.String())
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if w.cookie != nil {
		r.AddCookie(w.cookie)
	}
	if change != nil {
		change(r)
	}
	answer := httptest.NewRecorder()
	w.handler.ServeHTTP(answer, r)
	return answer
}

func fromHTMX(page string) func(*http.Request) {
	return func(r *http.Request) {
		r.Header.Set("HX-Request", "true")
		r.Header.Set("HX-Current-URL", page)
	}
}

// postOptions begins an enrolment or a sign-in.
func (w *testWeb) postOptions(t *testing.T, path, body string) json.RawMessage {
	t.Helper()
	answer := w.request("POST", path+"/options", body, nil)
	if answer.Code != http.StatusOK || answer.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("%s: status %d, %s", path, answer.Code, answer.Body)
	}
	return answer.Body.Bytes()
}

// enrol enrols the passkey of a new device over HTTP.
func (w *testWeb) enrol(t *testing.T, name string) *testDevice {
	t.Helper()
	device := newTestDevice(t)
	device.origin = w.address.String()
	options := w.postOptions(t, enrolmentPath, createTestLink(t, name))
	if answer := w.request(
		"POST",
		enrolmentPath,
		string(device.create(t, options)),
		nil,
	); answer.Code != http.StatusOK {
		t.Fatalf("status %d, %s", answer.Code, answer.Body)
	}
	return device
}

// signIn signs in with the passkey of a device over HTTP.
func (w *testWeb) signIn(t *testing.T, device *testDevice) {
	t.Helper()
	answer := w.request("POST", signInPath, string(device.sign(t, w.postOptions(t, signInPath, ""))), nil)
	cookies := answer.Result().Cookies()
	if answer.Code != http.StatusOK || len(cookies) != 1 {
		t.Fatalf("status %d, %d cookies, %s", answer.Code, len(cookies), answer.Body)
	}
	w.cookie = cookies[0]
}

// missing is a path behind the sign-in that needs neither tmux nor an agent.
const missing = "/missing"

func (w *testWeb) expectSignedIn(t *testing.T, want bool) {
	t.Helper()
	answer := w.request("GET", missing, "", nil)
	if want && answer.Code != http.StatusNotFound {
		t.Errorf("signed in, but status %d", answer.Code)
	}
	if !want {
		expectSignInPage(t, answer, signInPath)
	}
}

func expectSignInPage(t *testing.T, answer *httptest.ResponseRecorder, address string) {
	t.Helper()
	if answer.Code != http.StatusSeeOther || answer.Header().Get("Location") != address {
		t.Errorf("status %d, location %q, want %s", answer.Code, answer.Header().Get("Location"), address)
	}
}

var randomChallenge = regexp.MustCompile(`"challenge":"[^"]*"`)

// expectAnonymous checks that an answer doesn't tell which program this is.
func expectAnonymous(t *testing.T, what string, answer *httptest.ResponseRecorder) {
	t.Helper()
	var content bytes.Buffer
	_ = answer.Header().Write(&content)
	_, _ = content.Write(randomChallenge.ReplaceAll(answer.Body.Bytes(), nil))
	for _, name := range []string{"reeve", version()} {
		if strings.Contains(strings.ToLower(content.String()), name) {
			t.Errorf("%s names %q: %s", what, name, &content)
		}
	}
}

// TestPublicAddress takes the address of a site, with the host as browsers send it.
func TestPublicAddress(t *testing.T) {
	for text, want := range map[string]string{
		"https://agents.example.com":       "https://agents.example.com",
		"https://agents.example.com/":      "https://agents.example.com",
		"https://Agents.Example.com:443":   "https://agents.example.com",
		"HTTPS://agents.example.com:8443":  "https://agents.example.com:8443",
		"http://localhost:7433":            "http://localhost:7433",
		"http://localhost:80":              "http://localhost",
		"http://agents.example.com":        "",
		"http://127.0.0.1:7433":            "",
		"http://localhost.example.com":     "",
		"agents.example.com":               "",
		"//agents.example.com":             "",
		"https://":                         "",
		"https://:443":                     "",
		"https://agents.example.com:":      "",
		"https://agents.example.com:0443":  "",
		"https://agents.example.com/path":  "",
		"https://agents.example.com?a=b":   "",
		"https://agents.example.com?":      "",
		"https://agents.example.com#part":  "",
		"https://user@agents.example.com":  "",
		"https://agents.example.com:https": "",
	} {
		got, err := parsePublicAddress(text)
		if want == "" {
			if err == nil {
				t.Errorf("%s: %s, want an error", text, got)
			}
		} else if err != nil || got.String() != want {
			t.Errorf("%s: %v, error %v, want %s", text, got, err, want)
		}
	}
}

// TestPublicHost answers only for the public host, which the proxy passes on.
func TestPublicHost(t *testing.T) {
	for address, hosts := range map[string]map[string]int{
		"https://agents.example.com": {
			"agents.example.com":       http.StatusOK,
			"Agents.Example.com:443":   http.StatusOK,
			"agents.example.com:80":    http.StatusForbidden,
			"agents.example.com:7433":  http.StatusForbidden,
			"agents.example.com.":      http.StatusForbidden,
			"example.com":              http.StatusForbidden,
			"x.agents.example.com":     http.StatusForbidden,
			"localhost:7433":           http.StatusForbidden,
			"127.0.0.1:7433":           http.StatusForbidden,
			"":                         http.StatusForbidden,
			"agents.example.com@other": http.StatusForbidden,
		},
		"http://localhost:7433": {
			"localhost:7433": http.StatusOK,
			"localhost":      http.StatusForbidden,
			"localhost:80":   http.StatusForbidden,
			"127.0.0.1:7433": http.StatusForbidden,
		},
	} {
		web := startPublicWeb(t, address)
		for host, want := range hosts {
			answer := web.request("GET", signInPath, "", func(r *http.Request) {
				r.Host = host
				r.Header.Set("X-Forwarded-Host", web.address.Host)
			})
			if answer.Code != want {
				t.Errorf("%s, host %q: status %d, want %d", address, host, answer.Code, want)
			}
			expectAnonymous(t, host, answer)
		}
	}
}

// recordedRoutes has the patterns of the routes that are added to it.
type recordedRoutes []string

func (r *recordedRoutes) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	*r = append(*r, pattern)
}

// TestRoutesNeedSignIn requests every route without a sign-in and with a made-up
// cookie. Only those of the sign-in, the enrolment and the static files answer, and
// these don't tell which program this is.
func TestRoutesNeedSignIn(t *testing.T) {
	stateHome(t)
	logged := captureLog(t)
	web := startPublicWeb(t, "https://agents.example.com")
	guard := &signInGuard{}
	var open, guarded recordedRoutes
	guard.routeOpenPages(&open)
	routePages(&guarded, nil, nil, nil, &transcriber{}, true)

	want := []string{
		"GET /enroll", "GET /sign-in", "GET /static/{name}",
		"POST /enroll", "POST /enroll/options", "POST /sign-in", "POST /sign-in/options",
		"POST /sign-out",
	}
	if got := slices.Sorted(slices.Values(open)); !slices.Equal(got, want) {
		t.Errorf("open without a sign-in: %q", got)
	}
	if len(guarded) < 14 || !slices.Contains(guarded, "POST /panes/{id}/prompt") {
		t.Errorf("the other routes are %q", guarded)
	}

	files, err := webFiles.ReadDir("web/static")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		open = append(open, "GET /static/"+file.Name())
	}
	address := func(pattern string) (method, path string) {
		method, path, _ = strings.Cut(pattern, " ")
		return method, strings.NewReplacer("{$}", "", "{id}", "0", "{name}", "style.css").Replace(path)
	}
	for _, pattern := range open {
		method, path := address(pattern)
		expectAnonymous(t, pattern, web.request(method, path, "", nil))
	}

	cookies := map[string]*http.Cookie{
		"no cookie":    nil,
		"another one":  {Name: "__Host-signed-in", Value: "AAAAAAAAAAAAAAAAAAAAAAAAAA"},
		"an empty one": {Name: "__Host-signed-in"},
	}
	others := []string{
		"GET /missing",
		"GET /favicon.ico",
		"PUT /sign-in",
		"POST /static/style.css",
		"OPTIONS /",
		"GET /sign-in/",
	}
	for _, pattern := range slices.Concat(guarded, others) {
		if slices.Contains(open, pattern) {
			continue
		}
		method, path := address(pattern)
		for name, cookie := range cookies {
			web.cookie = cookie
			answer := web.request(method, path, "", nil)
			back := signInPath
			switch {
			case pattern == "GET /panes/{id}":
				back += "?next=%2Fpanes%2F0"
			case path == "/new":
				back += "?next=%2Fnew"
			}
			expectSignInPage(t, answer, back)
			expectAnonymous(t, pattern, answer)

			answer = web.request(method, path, "", fromHTMX("https://agents.example.com/"))
			if answer.Code != http.StatusNoContent || answer.Header().Get("HX-Redirect") != signInPath {
				t.Errorf("%s with %s: status %d, headers %v", pattern, name, answer.Code, answer.Header())
			}
			expectAnonymous(t, pattern, answer)
		}
	}

	// These requests are all refused, for an empty answer or token.
	if got := strings.Count(logged.String(), "\n"); got != 3 || strings.Count(logged.String(), "refused ") != 3 {
		t.Errorf("logged %s", logged)
	}
}

// TestPublicProtections has the same protections as the local mode, before and after
// the sign-in.
func TestPublicProtections(t *testing.T) {
	stateHome(t)
	logged := captureLog(t)
	web := startPublicWeb(t, "https://agents.example.com")
	web.signIn(t, web.enrol(t, "phone"))
	cookie := web.cookie

	for _, web.cookie = range []*http.Cookie{nil, cookie} {
		for _, path := range []string{signInPath, signInPath + "/options", enrolmentPath, "/sign-out", "/panes/0/prompt"} {
			for _, origin := range []string{"https://example.com", "null"} {
				answer := web.request("POST", path, "", func(r *http.Request) {
					r.Header.Set("Origin", origin)
					r.Header.Set("Sec-Fetch-Site", "cross-site")
				})
				if answer.Code != http.StatusForbidden || answer.Header().Get("Set-Cookie") != "" {
					t.Errorf("%s from %s: status %d, headers %v", path, origin, answer.Code, answer.Header())
				}
				expectAnonymous(t, path, answer)
			}
		}
		for _, path := range []string{signInPath, enrolmentPath, missing, styles} {
			header := web.request("GET", path, "", nil).Header()
			if header.Get("Content-Security-Policy") != contentPolicy || header.Get("Cache-Control") != "no-store" ||
				header.Get("X-Frame-Options") != "DENY" || header.Get("Referrer-Policy") != "same-origin" {
				t.Errorf("%s: headers %v", path, header)
			}
		}
	}
	web.expectSignedIn(t, true)
	if strings.Contains(logged.String(), "signed out") {
		t.Errorf("logged %s", logged)
	}
}

// TestPublicSignIn enrols a passkey and signs in with it. The cookie is as strict as
// the address allows, and the log has neither it nor the token of the link.
func TestPublicSignIn(t *testing.T) {
	for address, want := range map[string]string{
		"https://agents.example.com": "__Host-signed-in=*; Path=/; Max-Age=43200; HttpOnly; Secure; SameSite=Strict",
		"http://localhost:7433":      "signed-in=*; Path=/; Max-Age=43200; HttpOnly; SameSite=Strict",
	} {
		stateHome(t)
		logged := captureLog(t)
		web := startPublicWeb(t, address)
		web.expectSignedIn(t, false)
		token := createTestLink(t, "my phone")
		phone := newTestDevice(t)
		phone.origin = address
		created := phone.create(t, web.postOptions(t, enrolmentPath, token))
		answer := web.request("POST", enrolmentPath, string(created), nil)
		if answer.Code != http.StatusOK || answer.Body.Len() > 0 || answer.Header().Get("Set-Cookie") != "" {
			t.Errorf("enrolled with status %d, headers %v, %s", answer.Code, answer.Header(), answer.Body)
		}
		web.expectSignedIn(t, false)

		signed := string(phone.sign(t, web.postOptions(t, signInPath, "")))
		answer = web.request("POST", signInPath, signed, nil)
		cookie := answer.Header().Get("Set-Cookie")
		name, rest, _ := strings.Cut(cookie, "=")
		value, attributes, _ := strings.Cut(rest, ";")
		if got := name + "=*;" + attributes; got != want || len(value) < 26 {
			t.Errorf("the cookie is %s, want %s", cookie, want)
		}
		web.cookie = answer.Result().Cookies()[0]
		web.expectSignedIn(t, true)
		expectSignInPage(t, web.request("GET", signInPath+"?next=/panes/3", "", nil), "/panes/3")

		if again := web.request("POST", signInPath, signed, nil); again.Code != http.StatusForbidden ||
			again.Header().Get("Set-Cookie") != "" || again.Body.String() != "This attempt has expired. Try again.\n" {
			t.Errorf("the same answer again: status %d, %s", again.Code, again.Body)
		}
		// The sign-ins are in memory.
		restarted := startPublicWeb(t, address)
		restarted.cookie = web.cookie
		restarted.expectSignedIn(t, false)

		requireInOrder(t, logged.String(), `enrolled the passkey "my phone"`, `signed in with the passkey "my phone"`,
			`refused a sign-in: "the attempt has expired or was already finished"`)
		for _, secret := range []string{token, value} {
			if strings.Contains(logged.String(), secret) {
				t.Errorf("a secret in the log: %s", logged)
			}
		}
	}
}

// TestRefusedPasskeys has a text for the browser, and in the log a reason on one line.
func TestRefusedPasskeys(t *testing.T) {
	stateHome(t)
	captureLog(t)
	web := startPublicWeb(t, "https://agents.example.com")
	web.enrol(t, "phone")
	stranger := newTestDevice(t)
	withoutPIN := newTestDevice(t)
	withoutPIN.flags = protocol.FlagUserPresent
	ofAnotherSite := newTestDevice(t)
	ofAnotherSite.relyingParty = "example.com"
	token := createTestLink(t, "security key")

	for _, test := range []struct {
		path, body string
		status     int
		text, log  string
	}{
		{
			signInPath, string(stranger.sign(t, web.postOptions(t, signInPath, ""))), http.StatusForbidden,
			"This passkey was not accepted.", `refused a sign-in: "the passkey could not be verified: `,
		},
		{
			enrolmentPath, string(withoutPIN.create(t, web.postOptions(t, enrolmentPath, token))), http.StatusForbidden,
			"This passkey was not accepted.", "User verification required but flag not set by authenticator",
		},
		{
			enrolmentPath, string(ofAnotherSite.create(t, web.postOptions(t, enrolmentPath, token))), http.StatusForbidden,
			"This passkey was not accepted.", fmt.Sprintf(`Received %x"`, sha256.Sum256([]byte("example.com"))),
		},
		{signInPath, "a\nb", http.StatusForbidden, "This passkey was not accepted.", `refused a sign-in: "`},
		{enrolmentPath, "{}", http.StatusForbidden, "This passkey was not accepted.", `refused an enrolment: "`},
		{
			enrolmentPath + "/options", "SOMETHING", http.StatusForbidden,
			"This link has expired or was already used. Create a new one in the terminal.",
			`refused an enrolment: "the link has expired or was already used"`,
		},
		{
			signInPath, strings.Repeat("a", maxPasskeyAnswer+1), http.StatusRequestEntityTooLarge,
			"This request is too large.", "",
		},
		{
			enrolmentPath + "/options", strings.Repeat("a", maxRequest+1), http.StatusRequestEntityTooLarge,
			"This request is too large.", "",
		},
	} {
		logged := captureLog(t)
		answer := web.request("POST", test.path, test.body, nil)
		if answer.Code != test.status || answer.Body.String() != test.text+"\n" {
			t.Errorf("%s: status %d, %s, want %s", test.path, answer.Code, answer.Body, test.text)
		}
		if answer.Header().Get("Set-Cookie") != "" {
			t.Errorf("%s: a cookie", test.path)
		}
		lines := 1
		if test.log == "" {
			lines = 0
		}
		if !strings.Contains(logged.String(), test.log) || strings.Count(logged.String(), "\n") != lines ||
			strings.Contains(logged.String(), "SOMETHING") {
			t.Errorf("%s: logged %q, want %s", test.path, logged, test.log)
		}
		expectAnonymous(t, test.path, answer)
	}
}

// TestSignInPageBody reads nothing of a request for the sign-in page but its address.
func TestSignInPageBody(t *testing.T) {
	stateHome(t)
	web := startPublicWeb(t, "https://agents.example.com")
	body := strings.NewReader(strings.Repeat("a", maxPasskeyAnswer))
	answer := web.request("GET", signInPath+"?next=/panes/3", "", func(r *http.Request) {
		r.Header.Set("Content-Type", "multipart/form-data; boundary=a")
		r.Body = io.NopCloser(body)
	})
	if answer.Code != http.StatusOK || body.Len() != maxPasskeyAnswer {
		t.Errorf("status %d, %d bytes left", answer.Code, body.Len())
	}
}

// TestTooLargeRequest refuses a large request from a signed-in browser too, and doesn't
// read on if its length is not known.
func TestTooLargeRequest(t *testing.T) {
	stateHome(t)
	captureLog(t)
	web := startPublicWeb(t, "https://agents.example.com")
	web.signIn(t, web.enrol(t, "phone"))
	if answer := web.request("POST", "/panes/0/prompt", strings.Repeat("a", maxRequest+1), nil); answer.Code !=
		http.StatusRequestEntityTooLarge {
		t.Errorf("status %d", answer.Code)
	}

	body := strings.NewReader("process=1&text=" + strings.Repeat("a", 2*maxRequest))
	answer := web.request("POST", "/panes/0/prompt", "", func(r *http.Request) {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.ContentLength = -1
		r.Body = io.NopCloser(body)
	})
	if read := 2*maxRequest - body.Len(); answer.Code != http.StatusBadRequest || read > maxRequest+(64<<10) {
		t.Errorf("status %d after %d bytes", answer.Code, read)
	}
}

// TestSignInEnds lets a browser in for 12 hours, and then sends also the updates of an
// open page to the sign-in, which leads back to that page.
func TestSignInEnds(t *testing.T) {
	stateHome(t)
	captureLog(t)
	synctest.Test(t, func(t *testing.T) {
		web := startPublicWeb(t, "https://agents.example.com")
		phone := web.enrol(t, "phone")
		web.signIn(t, phone)
		time.Sleep(signInLifetime - time.Second)
		web.expectSignedIn(t, true)
		time.Sleep(time.Second)
		web.expectSignedIn(t, false)

		answer := web.request("GET", "/panes/3/updates?view=screen", "",
			fromHTMX("https://agents.example.com/panes/3?view=screen"))
		if answer.Code != http.StatusNoContent || answer.Body.Len() > 0 ||
			answer.Header().Get("HX-Redirect") != "/sign-in?next=%2Fpanes%2F3%3Fview%3Dscreen" {
			t.Errorf("status %d, headers %v, %s", answer.Code, answer.Header(), answer.Body)
		}

		web.signIn(t, phone)
		web.expectSignedIn(t, true)
	})
}

// TestRevokedSignIn signs out the browsers with a revoked passkey at their next request,
// and no others. One that is enrolled under the same name again doesn't count.
func TestRevokedSignIn(t *testing.T) {
	stateHome(t)
	logged := captureLog(t)
	phone := startPublicWeb(t, "https://agents.example.com")
	tablet := *phone
	phone.signIn(t, phone.enrol(t, "phone"))
	tablet.signIn(t, tablet.enrol(t, "tablet"))
	if err := revokePasskey("phone"); err != nil {
		t.Fatal(err)
	}
	(&testWeb{handler: phone.handler, address: phone.address}).enrol(t, "phone")

	answer := phone.request("GET", "/panes/0/updates", "", fromHTMX("https://agents.example.com/panes/0"))
	if answer.Header().Get("HX-Redirect") != "/sign-in?next=%2Fpanes%2F0" {
		t.Errorf("status %d, headers %v", answer.Code, answer.Header())
	}
	phone.expectSignedIn(t, false)
	tablet.expectSignedIn(t, true)
	if strings.Count(logged.String(), `signed out the passkey "phone", as it was revoked`) != 1 {
		t.Errorf("logged %s", logged)
	}
}

// TestSignOut signs out one browser, also if it keeps the cookie.
func TestSignOut(t *testing.T) {
	stateHome(t)
	logged := captureLog(t)
	web := startPublicWeb(t, "https://agents.example.com")
	phone := web.enrol(t, "phone")
	other := *web
	web.signIn(t, phone)
	other.signIn(t, phone)

	answer := web.request("POST", "/sign-out", "", nil)
	expectSignInPage(t, answer, signInPath)
	if want := "__Host-signed-in=; Path=/; Max-Age=0; HttpOnly; Secure; SameSite=Strict"; answer.Header().
		Get("Set-Cookie") != want {
		t.Errorf("the cookie is %q", answer.Header().Get("Set-Cookie"))
	}
	web.expectSignedIn(t, false)
	other.expectSignedIn(t, true)
	requireInOrder(t, logged.String(), `signed out the passkey "phone"`)
}

// TestSignInAgain ends the earlier sign-in of the browser, and no others.
func TestSignInAgain(t *testing.T) {
	stateHome(t)
	captureLog(t)
	web := startPublicWeb(t, "https://agents.example.com")
	phone := web.enrol(t, "phone")
	other := *web
	other.signIn(t, phone)
	web.signIn(t, phone)
	earlier := *web
	web.signIn(t, phone)
	earlier.expectSignedIn(t, false)
	web.expectSignedIn(t, true)
	other.expectSignedIn(t, true)
}

// TestUnreadablePasskeysSignOut lets nobody in while the passkey file can't be read, and
// still signs out for good.
func TestUnreadablePasskeysSignOut(t *testing.T) {
	stateHome(t)
	web := startPublicWeb(t, "https://agents.example.com")
	logged := captureLog(t)
	web.signIn(t, web.enrol(t, "phone"))
	path, err := passkeyPath()
	if err != nil {
		t.Fatal(err)
	}
	content := passkeyFileContent(t)
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	web.expectSignedIn(t, false)
	answer := web.request("POST", enrolmentPath+"/options", "SOMETHING", nil)
	if answer.Code != http.StatusInternalServerError ||
		answer.Body.String() != "Something went wrong on the server.\n" {
		t.Errorf("status %d, %s", answer.Code, answer.Body)
	}
	requireInOrder(t, logged.String(), "parse "+path, "refused an enrolment: ", "parse ")

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	web.expectSignedIn(t, true)

	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	web.request("POST", "/sign-out", "", nil)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	web.expectSignedIn(t, false)
}

// TestPageAddress leads back only to pages of this site.
func TestPageAddress(t *testing.T) {
	for address, want := range map[string]string{
		"/":                           "/",
		"":                            "/",
		"/panes/12":                   "/panes/12",
		"/panes/12?view=screen":       "/panes/12?view=screen",
		"/panes/12?view=conversation": "/panes/12?view=conversation",
		"/panes/12?view=other&a=b":    "/panes/12",
		"https://agents.example.com/panes/12?view=screen": "/panes/12?view=screen",
		"https://example.org/panes/12":                    "/panes/12",
		"https://example.org/":                            "/",
		"//example.org":                                   "/",
		"//example.org/panes/12":                          "/panes/12",
		`/\example.org`:                                   "/",
		"javascript:alert(1)":                             "/",
		"/panes/12/updates":                               "/",
		"/panes/12/../../x":                               "/",
		"/panes/%2e%2e":                                   "/",
		"/panes/12\n":                                     "/",
		"/static/style.css":                               "/",
		"%":                                               "/",
	} {
		if got := pageAddress(address); got != want {
			t.Errorf("%q: %q, want %q", address, got, want)
		}
	}
}

// TestSignInPages has pages that load only the app's own files, and nothing that would
// send the address of an enrolment link anywhere.
func TestSignInPages(t *testing.T) {
	stateHome(t)
	web := startPublicWeb(t, "https://agents.example.com")
	for address, button := range map[string]string{
		signInPath: `id="sign-in" type="button" data-next="/">Sign in with a passkey<`,
		signInPath + "?next=/panes/3%3Fview=screen": `data-next="/panes/3?view=screen"`,
		signInPath + "?next=/new":                   `data-next="/new"`,
		signInPath + `?next="><script>`:             `data-next="/"`,
		enrolmentPath:                               `id="create" type="button">Create a passkey<`,
	} {
		page := web.request("GET", address, "", nil).Body.String()
		requireInOrder(t, page, `<link rel="manifest" href="/static/manifest.json">`, "/static/passkeys.js", button)
		if strings.Contains(page, "htmx") {
			t.Errorf("%s loads htmx", address)
		}
	}

	files := regexp.MustCompile(`/static/[a-z.-]+`)
	used := map[string]bool{}
	for _, text := range []string{
		web.request("GET", signInPath, "", nil).Body.String(),
		web.request("GET", "/static/manifest.json", "", nil).Body.String(),
	} {
		for _, file := range files.FindAllString(text, -1) {
			used[file] = true
		}
	}
	for file := range maps.Keys(used) {
		if answer := web.request("GET", file, "", nil); answer.Code != http.StatusOK {
			t.Errorf("%s: status %d", file, answer.Code)
		}
	}
	if len(used) < 4 {
		t.Errorf("the pages use only %v", used)
	}
}

// TestSignOutButton is there only if there is a sign-in.
func TestSignOutButton(t *testing.T) {
	stateHome(t)
	captureLog(t)
	installAgents(t)
	const button = `action="/sign-out"`
	if page := openPage(t, &snapshots{}); strings.Contains(page, button) {
		t.Errorf("without a sign-in: %s", page)
	}
	web := startPublicWeb(t, "https://agents.example.com")
	web.signIn(t, web.enrol(t, "phone"))
	requireInOrder(t, web.request("GET", "/", "", nil).Body.String(), `class="none"`, button)
}
