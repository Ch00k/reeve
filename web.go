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
	handler, mode := localWeb(
		&snapshots{},
		settings.commands,
		settings.projects,
		settings.voice,
	), "this computer, without sign-in"
	if settings.public != nil {
		handler, err = publicWeb(settings.public, &snapshots{}, settings.commands, settings.projects, settings.voice)
		if err != nil {
			return fmt.Errorf("-url: %w", err)
		}
		mode = settings.public.String()
	}
	listener, err := net.ListenTCP("tcp", settings.address)
	if err != nil {
		return err
	}
	if settings.public != nil {
		err := changePasskeys(func(data *passkeyData) error {
			data.URL = settings.public.String()
			return nil
		})
		if err != nil {
			return err
		}
	}

	logPrograms()
	// A startup file of the login shell that hangs doesn't keep the page waiting.
	go settings.projects.ensureAll()
	if settings.voice != nil {
		log.Printf("recordings go to %s on OpenRouter", settings.voice.model)
	}
	log.Printf("listening on http://%s for %s", listener.Addr(), mode)
	server := http.Server{
		Handler:     handler,
		ReadTimeout: 10 * time.Second, // also for the headers
		// The browser waits no longer for an answer.
		WriteTimeout: time.Minute,
		IdleTimeout:  2 * time.Minute,
	}
	return server.Serve(listener)
}

// webSettings is what the arguments of the web mode ask for.
type webSettings struct {
	address *net.TCPAddr
	// public is the address at which a proxy serves the pages, or nil if they are
	// only for this computer.
	public   *url.URL
	commands startCommands
	// voice is nil if recordings are off.
	voice    *transcriber
	projects *projectSessions
}

func parseWebSettings(args []string) (webSettings, error) {
	flags := flag.NewFlagSet("reeve web", flag.ExitOnError)
	local := flags.Bool("local", false, "serve this computer only, without sign-in")
	public := flags.String("url", "", "serve the public https `address` of a proxy, with passkey sign-in")
	listen := flags.String("listen", "127.0.0.1:7433", "the `address` and port to listen on")
	claude := flags.String("claude", "", "the `command` that starts Claude Code in a shell (default claude)")
	codex := flags.String("codex", "", "the `command` that starts Codex in a shell (default codex --no-daemon,\n"+
		"with the ID of the conversation in the terminal title)")
	voiceKey := flags.String("voice-key", "", "turn on dictation, with the OpenRouter API key in this `file`")
	voiceModel := flags.String("voice-model", "", "the `model` on OpenRouter that transcribes: "+
		strings.Join(voiceModels, "\nor ")+" (default "+voiceModels[0]+")")
	var directories []string
	flags.Func("projects", "a `directory` whose subdirectories are your projects, to start agents in them in\n"+
		"a tmux session of its own. Repeat the option for more directories", func(directory string) error {
		directories = append(directories, directory)
		return nil
	})
	_ = flags.Parse(args) // exits on an error

	if flags.NArg() > 0 {
		return webSettings{}, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	if *local == (*public != "") {
		return webSettings{}, errors.New("reeve web needs either -local or -url:\n" +
			"  reeve web -local        serves this computer only, without sign-in\n" +
			"  reeve web -url ADDRESS  serves the public https address of a proxy, with passkey sign-in")
	}
	var publicAddress *url.URL
	if *public != "" {
		var err error
		if publicAddress, err = parsePublicAddress(*public); err != nil {
			return webSettings{}, fmt.Errorf("-url: %w", err)
		}
	}

	address, err := net.ResolveTCPAddr("tcp", *listen)
	if err != nil {
		return webSettings{}, fmt.Errorf("-listen: %w", err)
	}
	if *local && !address.IP.IsLoopback() {
		return webSettings{}, fmt.Errorf(
			"-listen %s: with -local, the address must be a loopback one, such as 127.0.0.1",
			*listen,
		)
	}
	voice, err := newTranscriber(*voiceKey, *voiceModel)
	if err != nil {
		return webSettings{}, err
	}
	projects, err := newProjectSessions(directories)
	if err != nil {
		return webSettings{}, fmt.Errorf("-projects: %w", err)
	}
	commands := startCommands{"claude": *claude, "codex": *codex}
	return webSettings{address, publicAddress, commands, voice, projects}, nil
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
func localWeb(
	shared *snapshots,
	commands startCommands,
	projects *projectSessions,
	voice *transcriber,
) http.Handler {
	mux := http.NewServeMux()
	routePages(mux, shared, commands, projects, voice, false)
	return protected(localOnly(mux))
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
