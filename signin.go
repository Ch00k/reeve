package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// signInLifetime is how long a browser stays signed in.
	signInLifetime = 12 * time.Hour
	// maxPasskeyAnswer limits what is read of a request before the sign-in, in bytes.
	maxPasskeyAnswer = 64 << 10
	// maxRequest limits the body of all other requests but recordings, in bytes.
	maxRequest = 1 << 20

	signInPath    = "/sign-in"
	enrolmentPath = "/enroll"
)

// parsePublicAddress returns the address at which a proxy serves the web mode, with
// its host as browsers send it.
func parsePublicAddress(text string) (*url.URL, error) {
	address, err := url.Parse(text)
	if err != nil {
		return nil, err
	}
	isLocal := address.Scheme == "http" && strings.EqualFold(address.Hostname(), "localhost")
	if address.Scheme != "https" && !isLocal {
		return nil, fmt.Errorf("%q must start with https://", text)
	}
	if address.Hostname() == "" || strings.HasSuffix(address.Host, ":") || strings.HasPrefix(address.Port(), "0") {
		return nil, fmt.Errorf("%q has no valid host", text)
	}
	host := withoutDefaultPort(address.Scheme, address.Host)
	address.Host = host
	if address.Path == "/" {
		address.Path = ""
	}
	if *address != (url.URL{Scheme: address.Scheme, Host: host}) {
		return nil, fmt.Errorf("%q must have only a host, such as https://agents.example.com", text)
	}
	return address, nil
}

// withoutDefaultPort returns a host as browsers send it.
func withoutDefaultPort(scheme, host string) string {
	port := ":443"
	if scheme == "http" {
		port = ":80"
	}
	return strings.TrimSuffix(strings.ToLower(host), port)
}

// publicWeb serves the pages at a public address, after a sign-in with a passkey.
func publicWeb(
	address *url.URL,
	shared *snapshots,
	commands startCommands,
	projects *projectSessions,
	voice *transcriber,
) (http.Handler, error) {
	site, err := newPasskeySite(address)
	if err != nil {
		return nil, err
	}
	guard := &signInGuard{site: site, isSecure: address.Scheme == "https"}
	mux := http.NewServeMux()
	guard.routeOpenPages(mux)
	pages := http.NewServeMux()
	routePages(pages, shared, commands, projects, voice, true)
	mux.Handle("/", guard.require(pages))
	return protected(onlyAt(address, limitRequest(mux, voice != nil))), nil
}

// onlyAt answers only requests for the public address, whose host the proxy has to
// pass on.
func onlyAt(address *url.URL, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if withoutDefaultPort(address.Scheme, r.Host) != address.Host {
			http.Error(w, "This server does not serve the host of this request.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func limitRequest(next http.Handler, hasVoice bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hasVoice && transcribePath.MatchString(r.URL.Path) {
			// Without a sign-in, it has to arrive too before the browser takes the answer.
			allowRecordingTime(w)
			// The transcriber refuses a larger one in the form that the page expects.
			r.Body = http.MaxBytesReader(w, r.Body, maxRecording)
			next.ServeHTTP(w, r)
			return
		}
		if r.ContentLength > maxRequest {
			refuseSize(w)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxRequest)
		next.ServeHTTP(w, r)
	})
}

func refuseSize(w http.ResponseWriter) {
	http.Error(w, "This request is too large.", http.StatusRequestEntityTooLarge)
}

// signInGuard lets only browsers that have signed in with a passkey to the pages. It
// keeps them in memory, so a restart signs them all out.
type signInGuard struct {
	site     *passkeySite
	isSecure bool

	mutex sync.Mutex
	// browsers are those that have signed in, by the hash of the token in their cookie.
	browsers map[string]signedInBrowser
}

type signedInBrowser struct {
	passkeyName  string
	credentialID []byte
	expiresAt    time.Time
}

// routeOpenPages routes all that answers without a sign-in. None of it tells which
// program this is.
func (g *signInGuard) routeOpenPages(mux router) {
	mux.HandleFunc("GET /static/{name}", serveStatic)
	mux.HandleFunc("GET "+signInPath, func(w http.ResponseWriter, r *http.Request) {
		next := pageAddress(r.URL.Query().Get("next"))
		if g.isSignedIn(r) {
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		renderPage(w, http.StatusOK, "sign-in.html", next)
	})
	mux.HandleFunc("POST "+signInPath+"/options", func(w http.ResponseWriter, _ *http.Request) {
		options, err := g.site.beginSignIn()
		answerOptions(w, "a sign-in", options, err)
	})
	mux.HandleFunc("POST "+signInPath, func(w http.ResponseWriter, r *http.Request) {
		answer, ok := readPasskeyAnswer(w, r)
		if !ok {
			return
		}
		key, err := g.site.finishSignIn(answer)
		if err != nil {
			refusePasskey(w, "a sign-in", err)
			return
		}
		g.signIn(w, r, key)
		log.Printf("signed in with the passkey %q", key.Name)
	})
	// It works also while the passkeys can't be read.
	mux.HandleFunc("POST /sign-out", g.signOut)
	mux.HandleFunc("GET "+enrolmentPath, func(w http.ResponseWriter, _ *http.Request) {
		renderPage(w, http.StatusOK, "enroll.html", nil)
	})
	mux.HandleFunc("POST "+enrolmentPath+"/options", func(w http.ResponseWriter, r *http.Request) {
		token, ok := readPasskeyAnswer(w, r)
		if !ok {
			return
		}
		options, err := g.site.beginEnrolment(string(token))
		answerOptions(w, "an enrolment", options, err)
	})
	mux.HandleFunc("POST "+enrolmentPath, func(w http.ResponseWriter, r *http.Request) {
		answer, ok := readPasskeyAnswer(w, r)
		if !ok {
			return
		}
		key, err := g.site.finishEnrolment(answer)
		if err != nil {
			refusePasskey(w, "an enrolment", err)
			return
		}
		log.Printf("enrolled the passkey %q", key.Name)
	})
}

// readPasskeyAnswer reads what a browser sends to sign in or to enrol a passkey. If it
// can't, it answers the request.
func readPasskeyAnswer(w http.ResponseWriter, r *http.Request) (answer []byte, ok bool) {
	answer, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPasskeyAnswer))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		refuseSize(w)
	case err != nil:
		http.Error(w, "This request could not be read.", http.StatusBadRequest)
	}
	return answer, err == nil
}

func answerOptions(w http.ResponseWriter, action string, options any, err error) {
	if err != nil {
		refusePasskey(w, action, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(options)
}

// refusePasskey answers a sign-in or an enrolment that failed. The browser shows the
// text of a refusal. The log has the reason, which can come from the browser. Its limit
// leaves room for a reason with two long host names.
func refusePasskey(w http.ResponseWriter, action string, err error) {
	log.Printf("refused %s: %.700q", action, err.Error())
	switch {
	case errors.Is(err, errLinkInvalid):
		http.Error(
			w,
			"This link has expired or was already used. Create a new one in the terminal.",
			http.StatusForbidden,
		)
	case errors.Is(err, errAttemptOver):
		http.Error(w, "This attempt has expired. Try again.", http.StatusForbidden)
	case errors.Is(err, errNotVerified):
		http.Error(w, "This passkey was not accepted.", http.StatusForbidden)
	default:
		http.Error(w, "Something went wrong on the server.", http.StatusInternalServerError)
	}
}

// require sends browsers that have not signed in to the sign-in page, and from there
// back to the page that they show. htmx would put the page of a redirect into a part
// of its own page, so it gets the address in a header. The status is one of success,
// as the page would otherwise say that the connection is lost.
func (g *signInGuard) require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case g.isSignedIn(r):
			next.ServeHTTP(w, r)
		case r.Header.Get("HX-Request") != "":
			w.Header().Set("HX-Redirect", signInAddress(r.Header.Get("HX-Current-URL")))
			w.WriteHeader(http.StatusNoContent)
		default:
			// A browser can miss the answer while it still sends a recording.
			_, _ = io.Copy(io.Discard, r.Body)
			http.Redirect(w, r, signInAddress(r.URL.String()), http.StatusSeeOther)
		}
	})
}

// signInAddress returns the address of the sign-in page that leads back to a page.
func signInAddress(page string) string {
	next := pageAddress(page)
	if next == "/" {
		return signInPath
	}
	return signInPath + "?next=" + url.QueryEscape(next)
}

var returnPath = regexp.MustCompile(`^/(panes/[0-9]+|new)$`)

// pageAddress returns the path of the page that an address leads to, or else that of
// the start page. The address can come from anyone, so nothing else of it is used.
func pageAddress(address string) string {
	page, err := url.Parse(address)
	if err != nil || !returnPath.MatchString(page.Path) {
		return "/"
	}
	if view := knownView(page.Query().Get("view")); view != "" {
		return page.Path + "?view=" + view
	}
	return page.Path
}

// signIn gives the browser a cookie that lets it to the pages. It ends an earlier
// sign-in of the browser, which Sign out would no longer reach.
func (g *signInGuard) signIn(w http.ResponseWriter, r *http.Request, key passkey) {
	if id, _, found := g.find(r); found {
		g.forget(id)
	}
	token := rand.Text()
	// Without the monotonic clock, the time in which a computer sleeps counts too.
	now := time.Now().Round(0)

	g.mutex.Lock()
	maps.DeleteFunc(g.browsers, func(_ string, browser signedInBrowser) bool { return !now.Before(browser.expiresAt) })
	if g.browsers == nil {
		g.browsers = map[string]signedInBrowser{}
	}
	g.browsers[string(hashToken(token))] = signedInBrowser{
		passkeyName:  key.Name,
		credentialID: key.Credential.ID,
		expiresAt:    now.Add(signInLifetime),
	}
	g.mutex.Unlock()

	http.SetCookie(w, g.cookie(token, int(signInLifetime.Seconds())))
}

// cookie returns the cookie of a signed-in browser. With the prefix in its name, a
// browser takes it only from this host and over TLS, which a test on localhost lacks.
func (g *signInGuard) cookie(token string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     g.cookieName(),
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   g.isSecure,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	}
}

func (g *signInGuard) cookieName() string {
	if g.isSecure {
		return "__Host-signed-in"
	}
	return "signed-in"
}

// isSignedIn reports whether the browser has signed in, with a passkey that still
// exists.
func (g *signInGuard) isSignedIn(r *http.Request) bool {
	id, browser, found := g.find(r)
	if !found || !time.Now().Round(0).Before(browser.expiresAt) {
		return false
	}
	enrolled, err := isEnrolled(browser.credentialID)
	if err != nil {
		log.Print(err)
		return false
	}
	if !enrolled && g.forget(id) {
		log.Printf("signed out the passkey %q, as it was revoked", browser.passkeyName)
	}
	return enrolled
}

func (g *signInGuard) signOut(w http.ResponseWriter, r *http.Request) {
	if id, browser, found := g.find(r); found && g.forget(id) {
		log.Printf("signed out the passkey %q", browser.passkeyName)
	}
	http.SetCookie(w, g.cookie("", -1))
	http.Redirect(w, r, signInPath, http.StatusSeeOther)
}

func (g *signInGuard) find(r *http.Request) (id string, browser signedInBrowser, found bool) {
	cookie, err := r.Cookie(g.cookieName())
	if err != nil {
		return "", signedInBrowser{}, false
	}
	id = string(hashToken(cookie.Value))
	g.mutex.Lock()
	defer g.mutex.Unlock()
	browser, found = g.browsers[id]
	return id, browser, found
}

func (g *signInGuard) forget(id string) (found bool) {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	_, found = g.browsers[id]
	delete(g.browsers, id)
	return found
}
