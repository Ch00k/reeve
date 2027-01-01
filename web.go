package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os/exec"
	"strings"
	"time"
)

// contentPolicy allows only the app's own files, without inline scripts, and
// keeps the app out of the frames of other sites.
const contentPolicy = "default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// serveWeb runs the web mode with its command line arguments.
func serveWeb(args []string) error {
	settings, err := parseWebSettings(args)
	if err != nil {
		return err
	}
	listener, err := net.ListenTCP("tcp", settings.address)
	if err != nil {
		return err
	}

	logPrograms()
	log.Printf("listening on http://%s", listener.Addr())
	server := http.Server{
		Handler:     localWeb(&snapshots{}, settings.commands),
		ReadTimeout: 10 * time.Second,
		IdleTimeout: 2 * time.Minute,
	}
	return server.Serve(listener)
}

// webSettings is what the arguments of the web mode ask for.
type webSettings struct {
	address  *net.TCPAddr
	commands startCommands
}

func parseWebSettings(args []string) (webSettings, error) {
	flags := flag.NewFlagSet("reeve web", flag.ExitOnError)
	local := flags.Bool("local", false, "serve this computer only, without sign-in")
	listen := flags.String("listen", "127.0.0.1:7433", "the loopback `address` and port to listen on")
	claude := flags.String("claude", "", "the `command` that starts Claude Code in a shell (default claude)")
	codex := flags.String("codex", "", "the `command` that starts Codex in a shell (default codex --no-daemon,\n"+
		"with the ID of the conversation in the terminal title)")
	_ = flags.Parse(args) // exits on an error

	if flags.NArg() > 0 {
		return webSettings{}, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	if !*local {
		return webSettings{}, errors.New("reeve web has no sign-in, so it serves only the computer it runs on.\n" +
			"To start it, confirm this with -local: reeve web -local")
	}

	address, err := net.ResolveTCPAddr("tcp", *listen)
	if err != nil {
		return webSettings{}, fmt.Errorf("-listen: %w", err)
	}
	if !address.IP.IsLoopback() {
		return webSettings{}, fmt.Errorf(
			"-listen %s: with -local, the address must be a loopback one, such as 127.0.0.1",
			*listen,
		)
	}
	return webSettings{address, startCommands{"claude": *claude, "codex": *codex}}, nil
}

// logPrograms logs where tmux and the agents are, as a service often has a
// shorter PATH than a shell.
func logPrograms() {
	for _, program := range []string{"tmux", "claude", "codex"} {
		path, err := exec.LookPath(program)
		if err != nil {
			log.Print(err)
			continue
		}
		log.Printf("found %s: %s", program, path)
	}
}

// localWeb serves the pages without sign-in.
func localWeb(shared *snapshots, commands startCommands) http.Handler {
	return protected(localOnly(webPages(shared, commands)))
}

// protected wraps all pages. It refuses changes that another site asks for,
// keeps the pages out of caches and frames, and limits what they can load. Other
// sites that a page links to don't learn its address.
func protected(next http.Handler) http.Handler {
	next = http.NewCrossOriginProtection().Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", contentPolicy)
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// localOnly answers only requests that come from this computer without a
// proxy. A web page elsewhere that points its own name to this computer sends
// that name as the host.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			http.Error(w, "Use localhost or a loopback address, such as 127.0.0.1.", http.StatusForbidden)
			return
		}
		if isProxied(r.Header) {
			http.Error(w, "Without sign-in, this server does not answer a proxy.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopbackHost reports whether a Host header names this computer.
func isLoopbackHost(host string) bool {
	name := (&url.URL{Host: host}).Hostname()
	address, err := netip.ParseAddr(name)
	return strings.EqualFold(name, "localhost") || err == nil && address.IsLoopback()
}

// isProxied reports whether a request has a header that a proxy adds.
func isProxied(header http.Header) bool {
	for name := range header {
		if name == "Forwarded" || name == "Via" || name == "X-Real-Ip" || strings.HasPrefix(name, "X-Forwarded-") {
			return true
		}
	}
	return false
}
