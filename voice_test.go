package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const testVoiceKey = "sk-or-v1-secret"

// openRouter stands in for OpenRouter. It answers with a status and a content, and
// keeps the requests that it got.
type openRouter struct {
	*httptest.Server
	status  int
	content string
	// delay is how long it takes to answer.
	delay    time.Duration
	requests []openRouterRequest
}

type openRouterRequest struct {
	authorization string
	body          map[string]any
}

func startOpenRouter(t *testing.T) *openRouter {
	t.Helper()
	o := &openRouter{status: http.StatusOK, content: `{"text":" Check the tmux pane. ","usage":{"cost":0.1}}`}
	o.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent := openRouterRequest{authorization: r.Header.Get("Authorization")}
		if err := json.NewDecoder(r.Body).Decode(&sent.body); err != nil || r.Method != http.MethodPost {
			t.Errorf("%s with a body that is no JSON: %v", r.Method, err)
		}
		o.requests = append(o.requests, sent)
		select {
		case <-time.After(o.delay):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Location", o.URL+"/elsewhere")
		w.WriteHeader(o.status)
		_, _ = io.WriteString(w, o.content)
	}))
	t.Cleanup(o.Close)
	return o
}

func (o *openRouter) transcriber(model string) *transcriber {
	return &transcriber{address: o.URL, key: testVoiceKey, model: model}
}

// sendRecording sends a recording from the page of a pane to a web mode.
func sendRecording(web http.Handler, target, mediaType, recording string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "http://localhost"+target, strings.NewReader(recording))
	r.Header.Set("Content-Type", mediaType)
	w := httptest.NewRecorder()
	web.ServeHTTP(w, r)
	return w
}

// requireTranscription checks an answer to a recording, which is always JSON.
func requireTranscription(t *testing.T, w *httptest.ResponseRecorder, status int, field, want string) {
	t.Helper()
	var content map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &content); err != nil {
		t.Fatalf("%v in %s", err, w.Body)
	}
	text, found := content[field]
	if w.Code != status || w.Header().Get("Content-Type") != "application/json" || len(content) != 1 ||
		!found || !strings.Contains(text, want) || want == "" && text != "" {
		t.Errorf("status %d, headers %v, %v, want %d with the %s %q", w.Code, w.Header(), content, status, field, want)
	}
}

// writeVoiceKey writes a key file with a mode.
func writeVoiceKey(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestVoiceSettings has voice off without a key file, and reads the key and the model
// from the options.
func TestVoiceSettings(t *testing.T) {
	key := writeVoiceKey(t, "  "+testVoiceKey+"\n", 0o600)
	for _, test := range []struct {
		arguments []string
		want      *transcriber
	}{
		{nil, nil},
		{[]string{"-voice-key", key}, &transcriber{transcriptionAddress, testVoiceKey, maiModel}},
		{[]string{"-voice-key", key, "-voice-model", maiModel}, &transcriber{transcriptionAddress, testVoiceKey, maiModel}},
		{
			[]string{"-voice-key", key, "-voice-model", scribeModel},
			&transcriber{transcriptionAddress, testVoiceKey, scribeModel},
		},
	} {
		settings, err := parseWebSettings(append([]string{"-local"}, test.arguments...))
		if err != nil {
			t.Errorf("%q: %v", test.arguments, err)
			continue
		}
		if got := settings.voice; (got == nil) != (test.want == nil) || got != nil && *got != *test.want {
			t.Errorf("%q: %+v, want %+v", test.arguments, got, test.want)
		}
	}
}

// TestVoiceSettingsRefused doesn't start with options that can't work, and says why,
// without the key.
func TestVoiceSettingsRefused(t *testing.T) {
	key := writeVoiceKey(t, testVoiceKey, 0o600)
	pipe := filepath.Join(t.TempDir(), "pipe")
	if err := unix.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		arguments []string
		want      string
	}{
		"missing":              {[]string{"-voice-key", key + "-missing"}, "no such file"},
		"empty":                {[]string{"-voice-key", writeVoiceKey(t, " \n", 0o600)}, "is empty"},
		"readable by a group":  {[]string{"-voice-key", writeVoiceKey(t, testVoiceKey, 0o640)}, "other users have access"},
		"readable by everyone": {[]string{"-voice-key", writeVoiceKey(t, testVoiceKey, 0o604)}, "other users have access"},
		"a directory":          {[]string{"-voice-key", t.TempDir()}, "not a regular file"},
		"a pipe":               {[]string{"-voice-key", pipe}, "not a regular file"},
		"an export line": {
			[]string{"-voice-key", writeVoiceKey(t, "export KEY="+testVoiceKey, 0o600)}, "must have only the API key",
		},
		"the key itself":     {[]string{"-voice-key", testVoiceKey}, "not the key itself"},
		"the key in a space": {[]string{"-voice-key", " " + testVoiceKey}, "not the key itself"},
		"two lines": {
			[]string{"-voice-key", writeVoiceKey(t, testVoiceKey+"\n"+testVoiceKey, 0o600)}, "must have only the API key",
		},
		"another model":       {[]string{"-voice-key", key, "-voice-model", "openai/whisper-1"}, maiModel + ", " + scribeModel},
		"a model without key": {[]string{"-voice-model", maiModel}, "-voice-model needs -voice-key"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseWebSettings(append([]string{"-local"}, test.arguments...))
			if err == nil || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), "secret") {
				t.Errorf("error %v, want %q", err, test.want)
			}
		})
	}
}

// TestVoiceIsOptional has the button, its script and the route for recordings only if
// voice is on.
func TestVoiceIsOptional(t *testing.T) {
	requireProgram(t, "tmux")
	captureLog(t)
	shared := &snapshots{}
	hold(shared)
	for name, test := range map[string]struct {
		voice *transcriber
		marks int
		code  int
	}{
		"off": {nil, 0, http.StatusNotFound},
		"on":  {startOpenRouter(t).transcriber(maiModel), 3, http.StatusOK},
	} {
		web := localWeb(shared, nil, nil, test.voice)
		page := httptest.NewRecorder()
		web.ServeHTTP(page, httptest.NewRequest("GET", "http://localhost/panes/0", nil))
		marks := 0
		for _, mark := range []string{`src="/static/voice.js"`, `id="mic"`, `id="voice"`} {
			marks += strings.Count(page.Body.String(), mark)
		}
		if marks != test.marks {
			t.Errorf("%s: %d marks of voice in %s", name, marks, page.Body)
		}
		if w := sendRecording(web, "/panes/0/transcribe?process=1", "audio/mp4", "sound"); w.Code != test.code {
			t.Errorf("%s: a recording gets the status %d, %s", name, w.Code, w.Body)
		}
	}
}

// TestTranscribe sends a recording to OpenRouter as its documentation says, and returns
// the text. The log says what happened, without the text and the key.
func TestTranscribe(t *testing.T) {
	requireProgram(t, "tmux")
	for mediaType, format := range map[string]string{"audio/mp4;codecs=mp4a.40.2": "m4a", "audio/ogg; codecs=opus": "ogg"} {
		logged := captureLog(t)
		router := startOpenRouter(t)
		web := localWeb(&snapshots{}, nil, nil, router.transcriber(scribeModel))
		w := sendRecording(web, "/panes/7/transcribe?process=1", mediaType, "sound")
		requireTranscription(t, w, http.StatusOK, "text", "Check the tmux pane.")

		if len(router.requests) != 1 {
			t.Fatalf("%d requests", len(router.requests))
		}
		sent := router.requests[0]
		body, _ := json.Marshal(sent.body)
		want := fmt.Sprintf(
			`{"input_audio":{"data":"c291bmQ=","format":"%s"},"language":"en","model":"elevenlabs/scribe-v3"}`, format,
		)
		if string(body) != want || sent.authorization != "Bearer "+testVoiceKey {
			t.Errorf("sent %s with %q, want %s", body, sent.authorization, want)
		}
		if want := `sent a recording from pane "%7" to elevenlabs/scribe-v3: 5 bytes, status 200` + "\n"; !strings.HasSuffix(
			logged.String(),
			want,
		) ||
			strings.Count(logged.String(), "\n") != 1 {
			t.Errorf("logged %q, want %q", logged, want)
		}
	}
}

// TestTranscribeSilence returns an empty text, which the page can tell from a failure.
func TestTranscribeSilence(t *testing.T) {
	requireProgram(t, "tmux")
	captureLog(t)
	router := startOpenRouter(t)
	router.content = `{"text":""}`
	w := sendRecording(
		localWeb(&snapshots{}, nil, nil, router.transcriber(maiModel)),
		"/panes/0/transcribe?process=1",
		"audio/mp4",
		"sound",
	)
	requireTranscription(t, w, http.StatusOK, "text", "")
}

// TestTranscribeFailures tells the user what to do, asks OpenRouter only once, and logs
// the status without what OpenRouter says.
func TestTranscribeFailures(t *testing.T) {
	requireProgram(t, "tmux")
	limit := transcriptionLimit
	t.Cleanup(func() { transcriptionLimit = limit })
	for name, test := range map[string]struct {
		status  int
		content string
		delay   time.Duration
		want    refusal
		logged  string
	}{
		"refused key": {http.StatusUnauthorized, `{"error":{"message":"private"}}`, 0, keyRefused, "status 401"},
		"no credit":   {http.StatusPaymentRequired, `{"error":{"message":"private"}}`, 0, creditUsed, "status 402"},
		"limit of the key": {
			http.StatusForbidden, `{"error":{"metadata":{"limit_source":"openrouter_key_limit"}}}`, 0, creditUsed, "status 403",
		},
		"forbidden":       {http.StatusForbidden, `{"error":{"message":"private"}}`, 0, transcriptionFailed, "status 403"},
		"late provider":   {http.StatusGatewayTimeout, "private", 0, transcriptionLate, "status 504"},
		"late answer":     {http.StatusOK, `{"text":"private"}`, time.Minute, transcriptionLate, "deadline exceeded"},
		"bad request":     {http.StatusBadRequest, `{"error":{"message":"private"}}`, 0, transcriptionFailed, "status 400"},
		"provider down":   {http.StatusBadGateway, "private", 0, transcriptionFailed, "status 502"},
		"a redirect":      {http.StatusTemporaryRedirect, "private", 0, transcriptionFailed, "status 307"},
		"no JSON":         {http.StatusOK, "<p>private", 0, transcriptionFailed, "status 200 without a text"},
		"JSON without it": {http.StatusOK, `{"error":{"message":"private"}}`, 0, transcriptionFailed, "status 200 without a text"},
	} {
		t.Run(name, func(t *testing.T) {
			logged := captureLog(t)
			router := startOpenRouter(t)
			router.status, router.content, router.delay = test.status, test.content, test.delay
			transcriptionLimit = limit
			if test.delay > 0 {
				// A busy computer still sends the request in this time.
				transcriptionLimit = 2 * time.Second
			}
			web := localWeb(&snapshots{}, nil, nil, router.transcriber(maiModel))
			w := sendRecording(web, "/panes/0/transcribe?process=1", "audio/mp4", "sound")
			requireTranscription(t, w, http.StatusBadGateway, "error", string(test.want))
			// This waits for the end of a request that got no answer in time.
			router.Close()
			if len(router.requests) != 1 {
				t.Errorf("%d requests", len(router.requests))
			}
			if !strings.HasSuffix(logged.String(), test.logged+"\n") || strings.Contains(logged.String(), "private") ||
				strings.Contains(logged.String(), testVoiceKey) {
				t.Errorf("logged %q, want %q", logged, test.logged)
			}
		})
	}

	t.Run("unreachable", func(t *testing.T) {
		logged := captureLog(t)
		router := startOpenRouter(t)
		router.Close()
		web := localWeb(&snapshots{}, nil, nil, router.transcriber(maiModel))
		w := sendRecording(web, "/panes/0/transcribe?process=1", "audio/mp4", "sound")
		requireTranscription(t, w, http.StatusBadGateway, "error", string(transcriptionFailed))
		if !strings.Contains(logged.String(), "connection refused") || strings.Contains(logged.String(), testVoiceKey) {
			t.Errorf("logged %q", logged)
		}
	})

	t.Run("late connection", func(t *testing.T) {
		captureLog(t)
		// Connections to it wait, as it takes none.
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		usual := http.DefaultTransport
		t.Cleanup(func() { http.DefaultTransport = usual })
		impatient := usual.(*http.Transport).Clone()
		impatient.TLSHandshakeTimeout = 50 * time.Millisecond
		http.DefaultTransport = impatient

		voice := &transcriber{address: "https://" + listener.Addr().String(), key: testVoiceKey, model: maiModel}
		w := sendRecording(
			localWeb(&snapshots{}, nil, nil, voice),
			"/panes/0/transcribe?process=1",
			"audio/mp4",
			"sound",
		)
		requireTranscription(t, w, http.StatusBadGateway, "error", string(transcriptionLate))
	})
}

// TestTranscribeRefused refuses what can't be a recording from the page, without a
// request to OpenRouter.
func TestTranscribeRefused(t *testing.T) {
	router := startOpenRouter(t)
	web := localWeb(&snapshots{}, nil, nil, router.transcriber(maiModel))
	const path = "/panes/0/transcribe"
	for name, test := range map[string]struct {
		target, mediaType, recording string
		status                       int
		want                         string
	}{
		"no process":     {path, "audio/mp4", "sound", http.StatusBadRequest, "process"},
		"another format": {path + "?process=1", "audio/webm;codecs=opus", "sound", http.StatusUnsupportedMediaType, "format"},
		"no format":      {path + "?process=1", "", "sound", http.StatusUnsupportedMediaType, "format"},
		"empty":          {path + "?process=1", "audio/mp4", "", http.StatusBadRequest, "is empty"},
		"too large": {
			path + "?process=1", "audio/mp4", strings.Repeat("s", maxRecording+1),
			http.StatusRequestEntityTooLarge, "too large",
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := sendRecording(web, test.target, test.mediaType, test.recording)
			requireTranscription(t, w, test.status, "error", test.want)
		})
	}
	if len(router.requests) > 0 {
		t.Errorf("%d requests", len(router.requests))
	}
}

// startPublicVoice starts a public web mode with voice, in which a browser has signed in.
func startPublicVoice(t *testing.T, voice *transcriber) *testWeb {
	t.Helper()
	stateHome(t)
	web := startPublicWeb(t, "https://agents.example.com")
	handler, err := publicWeb(web.address, &snapshots{}, nil, nil, voice)
	if err != nil {
		t.Fatal(err)
	}
	web.handler = handler
	web.signIn(t, web.enrol(t, "phone"))
	return web
}

// TestRecordingLimits takes recordings of up to 10 MB at the public address, and other
// requests of up to 1 MB as before, which is the limit for all without voice. Without a
// sign-in, a recording leads to the sign-in page and not to OpenRouter.
func TestRecordingLimits(t *testing.T) {
	requireProgram(t, "tmux")
	captureLog(t)
	router := startOpenRouter(t)
	web := startPublicVoice(t, router.transcriber(maiModel))
	const path = "/panes/0/transcribe?process=1"
	send := func(path string, size int) *httptest.ResponseRecorder {
		return web.request("POST", path, strings.Repeat("s", size), func(r *http.Request) {
			r.Header.Set("Content-Type", "audio/mp4")
		})
	}

	requireTranscription(t, send(path, maxRecording), http.StatusOK, "text", "Check")
	requireTranscription(t, send(path, maxRecording+1), http.StatusRequestEntityTooLarge, "error", "too large")
	refuseLarge := func(path string) {
		t.Helper()
		if w := send(path, maxRequest+1); w.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s: status %d", path, w.Code)
		}
	}
	refuseLarge("/panes/0/prompt")
	refuseLarge("/panes/0/transcribe/more?process=1")

	web.cookie = nil
	expectSignInPage(t, send(path, maxRecording), signInPath)
	if len(router.requests) != 1 {
		t.Errorf("%d requests", len(router.requests))
	}

	web = startPublicVoice(t, nil)
	refuseLarge(path)
}

// slowReader gives its text in two parts, with a pause before the second one.
type slowReader struct {
	parts []string
	pause time.Duration
}

func (s *slowReader) Read(buffer []byte) (int, error) {
	if len(s.parts) == 0 {
		return 0, io.EOF
	}
	if len(s.parts) == 1 {
		time.Sleep(s.pause)
	}
	n := copy(buffer, s.parts[0])
	s.parts = s.parts[1:]
	return n, nil
}

// TestRecordingTime gives a recording more time to arrive and to be transcribed than the
// server gives other requests, but no more than its own limit.
func TestRecordingTime(t *testing.T) {
	requireProgram(t, "tmux")
	const serverLimit = 300 * time.Millisecond
	limit := uploadLimit
	t.Cleanup(func() { uploadLimit = limit })
	captureLog(t)
	router := startOpenRouter(t)
	router.delay = 3 * serverLimit

	server := httptest.NewUnstartedServer(localWeb(&snapshots{}, nil, nil, router.transcriber(maiModel)))
	server.Config.ReadTimeout, server.Config.WriteTimeout = serverLimit, serverLimit
	server.Start()
	t.Cleanup(server.Close)
	send := func(path, mediaType string) (status int, content string) {
		t.Helper()
		body := &slowReader{parts: []string{"text=", "sound"}, pause: 2 * serverLimit}
		response, err := server.Client().Post(server.URL+path, mediaType, body)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		read, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, string(read)
	}

	const path = "/panes/0/transcribe?process=1"
	if status, content := send(path, "audio/mp4"); status != http.StatusOK || !strings.Contains(content, "Check") {
		t.Errorf("status %d, %s", status, content)
	}

	uploadLimit = serverLimit
	status, content := send(path, "audio/mp4")
	if status != http.StatusRequestTimeout || !strings.Contains(content, "did not arrive") {
		t.Errorf("a late recording: status %d, %s", status, content)
	}
	if len(router.requests) != 1 {
		t.Errorf("%d requests", len(router.requests))
	}
}

// writeHints writes .reeve/hints in a directory, which it creates if needed.
func writeHints(t *testing.T, directory, content string) {
	t.Helper()
	writeSessionFile(t, filepath.Join(directory, ".reeve", "hints"), content)
}

// TestHintsOfPane sends the hints for the directory of the agent's pane, as they are at
// the time of the recording, but none if another process is there than the page showed.
// The log doesn't have them.
func TestHintsOfPane(t *testing.T) {
	project := filepath.Join(t.TempDir(), "project")
	writeHints(t, project, "tmux\nhtmx\n")
	bin := filepath.Join(installStandIns(t), "bin")
	pane := startTmux(t, "-c", project, "env", filepath.Join(bin, "claude"))
	process := waitForAgent(t, pane, "claude", 0).pid
	logged := captureLog(t)
	router := startOpenRouter(t)
	web := localWeb(&snapshots{}, nil, nil, router.transcriber(maiModel))
	send := func(process int) any {
		t.Helper()
		path := fmt.Sprintf("%s/transcribe?process=%d", paneAddress(pane), process)
		requireTranscription(t, sendRecording(web, path, "audio/mp4", "sound"), http.StatusOK, "text", "Check")
		return router.requests[len(router.requests)-1].body["keyterms"]
	}

	if got := fmt.Sprint(send(process)); got != "[tmux htmx]" {
		t.Errorf("hints %s", got)
	}
	writeHints(t, project, "lazygit\n")
	if got := fmt.Sprint(send(process)); got != "[lazygit]" {
		t.Errorf("hints after a change: %s", got)
	}
	if got := send(process + 1); got != nil {
		t.Errorf("hints for another process: %v", got)
	}
	for _, hint := range []string{"tmux", "htmx", "lazygit"} {
		if strings.Contains(logged.String(), hint) {
			t.Errorf("logged %q", logged)
		}
	}
}

// TestFindHints takes only the nearest file, and looks above the directory only inside
// the home directory.
func TestFindHints(t *testing.T) {
	logged := captureLog(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// The home directory can be a symbolic link.
	home := filepath.Join(root, "home")
	writeHints(t, root, "outside")
	writeHints(t, home, "home")
	writeHints(t, filepath.Join(home, "work"), "work")
	writeHints(t, filepath.Join(home, "work", "api"), "api")
	writeHints(t, filepath.Join(home, "blank"), "\n")
	writeHints(t, filepath.Join(root, "homework"), "homework")
	for _, dir := range []string{"home/work/web/src", "home/work/api/src", "home/other", "home/blank/src", "homework/src"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// This one has a directory for hints, but none in it.
	if err := os.Mkdir(filepath.Join(home, "work", "web", ".reeve"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", link)
	for directory, want := range map[string]string{
		"home/work/api":     "api",
		"home/work/api/src": "api",
		"home/work/web/src": "work",
		"home/work":         "work",
		"home/other":        "home",
		"home":              "home",
		"home/blank/src":    "",
		"homework":          "homework",
		"homework/src":      "",
		"home/gone":         "home",
	} {
		if got := strings.Join(readHints(filepath.Join(root, directory), maiModel), ", "); got != want {
			t.Errorf("%s: hints %q, want %q", directory, got, want)
		}
	}
	t.Chdir(filepath.Join(home, "work"))
	if got := readHints("", maiModel); got != nil {
		t.Errorf("without a directory: hints %q", got)
	}
	if logged.Len() > 0 {
		t.Errorf("logged %q", logged)
	}
}

// TestUnsafeHints takes no hints that a symbolic link leads to, and waits for no pipe.
// It does not go on to the parent directory either, and says in the log why.
func TestUnsafeHints(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	writeHints(t, root, "parent")
	secret := filepath.Join(t.TempDir(), "secret")
	writeHints(t, secret, "xyzzy")

	for name, put := range map[string]func(directory string) error{
		"file link": func(directory string) error {
			return os.Symlink(filepath.Join(secret, ".reeve", "hints"), filepath.Join(directory, ".reeve", "hints"))
		},
		"pipe":      func(directory string) error { return unix.Mkfifo(filepath.Join(directory, ".reeve", "hints"), 0o600) },
		"directory": func(directory string) error { return os.Mkdir(filepath.Join(directory, ".reeve", "hints"), 0o700) },
		"large file": func(directory string) error {
			return os.WriteFile(filepath.Join(directory, ".reeve", "hints"), make([]byte, maxHintFile+1), 0o600)
		},
		"directory link": func(directory string) error {
			if err := os.Remove(filepath.Join(directory, ".reeve")); err != nil {
				return err
			}
			return os.Symlink(filepath.Join(secret, ".reeve"), filepath.Join(directory, ".reeve"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			logged := captureLog(t)
			directory := filepath.Join(root, name)
			if err := os.MkdirAll(filepath.Join(directory, ".reeve"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := put(directory); err != nil {
				t.Fatal(err)
			}
			if got := readHints(directory, maiModel); got != nil {
				t.Errorf("hints %q", got)
			}
			if !strings.Contains(logged.String(), "no hints for a recording: ") ||
				strings.Contains(logged.String(), "xyzzy") {
				t.Errorf("logged %q", logged)
			}
		})
	}
}

// TestUsableHints leaves out the lines for which OpenRouter would refuse the recording,
// which depend on the model, and what is over 200 lines.
func TestUsableHints(t *testing.T) {
	content := strings.Join([]string{
		"  tmux\t", "", "Claude Code\r", strings.Repeat("a", 50), strings.Repeat("a", 51), strings.Repeat("ä", 50),
		"one two three four five", "one two three four five six", "map[string]any", `C:\bin`, "a\x01b", "a\xffb",
	}, "\n")
	both := []string{
		"tmux", "Claude Code", strings.Repeat("a", 50), strings.Repeat("ä", 50), "one two three four five",
	}
	for model, want := range map[string][]string{
		maiModel:    append(slices.Clone(both), "one two three four five six", "map[string]any", `C:\bin`),
		scribeModel: both,
	} {
		if got := usableHints(content, model); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", model, got, want)
		}

		var many strings.Builder
		for i := range 300 {
			fmt.Fprintf(&many, "\nterm%d\n", i)
		}
		got := usableHints(many.String(), model)
		if len(got) != 200 || got[0] != "term0" || got[199] != "term199" {
			t.Errorf("%s: %d of 300 hints", model, len(got))
		}
	}
}
