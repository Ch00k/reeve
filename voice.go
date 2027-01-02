package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	maiModel    = "microsoft/mai-transcribe-2.5"
	scribeModel = "elevenlabs/scribe-v3"

	transcriptionAddress = "https://openrouter.ai/api/v1/audio/transcriptions"

	// maxRecording limits a recording, in bytes. Five minutes at 64 kbit/s have a
	// quarter of it, but a browser can choose another rate.
	maxRecording = 10 << 20
	// maxTranscription limits what is read of an answer of OpenRouter, in bytes.
	maxTranscription = 1 << 20
)

// voiceModels are the models that can transcribe a recording, with the default first.
var voiceModels = []string{maiModel, scribeModel}

// recordingFormats has OpenRouter's names of the formats that browsers record.
var recordingFormats = map[string]string{"audio/mp4": "m4a", "audio/ogg": "ogg"}

// uploadLimit is how long a recording may take to arrive, and transcriptionLimit how
// long OpenRouter may take to transcribe it.
var uploadLimit, transcriptionLimit = 2 * time.Minute, time.Minute

const (
	keyRefused refusal = "OpenRouter refused the API key. Put a valid one into the key file, then restart Reeve."
	creditUsed refusal = "The credit of your OpenRouter key is used up. " +
		"Add credit or raise the limit of the key, then try again."
	transcriptionLate   refusal = "OpenRouter did not answer in time. Try again."
	transcriptionFailed refusal = "OpenRouter could not transcribe the recording. Try again."
)

// transcriber turns recordings into text with a model on OpenRouter.
type transcriber struct {
	address string
	key     string
	model   string
}

// newTranscriber returns the transcriber for the options of the web mode, or nil
// without a key file, as voice is off then.
func newTranscriber(keyFile, model string) (*transcriber, error) {
	if keyFile == "" {
		if model != "" {
			return nil, errors.New("-voice-model needs -voice-key")
		}
		return nil, nil
	}
	if model == "" {
		model = voiceModels[0]
	}
	if !slices.Contains(voiceModels, model) {
		return nil, fmt.Errorf("-voice-model: %q must be one of %s", model, strings.Join(voiceModels, ", "))
	}
	key, err := readVoiceKey(keyFile)
	if err != nil {
		return nil, fmt.Errorf("-voice-key: %w", err)
	}
	return &transcriber{address: transcriptionAddress, key: key, model: model}, nil
}

// readVoiceKey reads the API key from a file that no other user can read.
func readVoiceKey(path string) (string, error) {
	if strings.HasPrefix(strings.TrimSpace(path), "sk-") {
		// The error must not show it, as a service logs that.
		return "", errors.New("this needs the path of a file with the API key, not the key itself")
	}
	// Opening a pipe would wait for a writer.
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("other users have access to %s. Run chmod 600 on it", path)
	}

	content, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(content))
	if key == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	// Such a key can't be in a header.
	if strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", fmt.Errorf("%s must have only the API key", path)
	}
	return key, nil
}

var transcribePath = regexp.MustCompile(`^/panes/[^/]+/transcribe$`)

// allowRecordingTime gives a request the time that a recording needs, as the server's own
// limits are for short requests.
func allowRecordingTime(w http.ResponseWriter) {
	connection := http.NewResponseController(w)
	_ = connection.SetReadDeadline(time.Now().Add(uploadLimit))
	_ = connection.SetWriteDeadline(time.Now().Add(uploadLimit + transcriptionLimit + 10*time.Second))
}

// transcription is the answer to a recording: its Text, or an Error for the user.
type transcription struct {
	Text  *string `json:"text,omitempty"`
	Error string  `json:"error,omitempty"`
}

// serve answers a recording from the page of a pane with its text.
func (t *transcriber) serve(w http.ResponseWriter, r *http.Request) {
	answer := func(status int, content transcription) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(content)
	}
	process, err := strconv.Atoi(r.URL.Query().Get("process"))
	if err != nil {
		answer(http.StatusBadRequest, transcription{Error: "The process of the agent is missing."})
		return
	}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	format, known := recordingFormats[mediaType]
	if !known {
		answer(http.StatusUnsupportedMediaType, transcription{Error: "This format can't be transcribed."})
		return
	}

	allowRecordingTime(w)
	recording, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRecording))
	switch {
	case errors.As(err, new(*http.MaxBytesError)):
		answer(http.StatusRequestEntityTooLarge, transcription{Error: "The recording is too large."})
		return
	case err != nil:
		answer(http.StatusRequestTimeout, transcription{Error: "The recording did not arrive. Try again."})
		return
	case len(recording) == 0:
		answer(http.StatusBadRequest, transcription{Error: "The recording is empty."})
		return
	}
	// A deadline that passes later would cancel the request.
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})

	pane := "%" + r.PathValue("id")
	hints := paneHints(shownAgent{pane: pane, process: process}, t.model)
	text, outcome, err := t.transcribe(r.Context(), recording, format, hints)
	log.Printf("sent a recording from pane %q to %s: %d bytes, %s", pane, t.model, len(recording), outcome)
	if err != nil {
		answer(http.StatusBadGateway, transcription{Error: err.Error()})
		return
	}
	answer(http.StatusOK, transcription{Text: &text})
}

// transcribe returns the text of a recording. Its error is a refusal, and the outcome
// says for the log how it went, without anything that was said.
func (t *transcriber) transcribe(
	ctx context.Context,
	recording []byte,
	format string,
	hints []string,
) (text, outcome string, err error) {
	type audio struct {
		Data   []byte `json:"data"`
		Format string `json:"format"`
	}
	body, err := json.Marshal(struct {
		Model    string   `json:"model"`
		Language string   `json:"language"`
		Keyterms []string `json:"keyterms,omitempty"`
		Audio    audio    `json:"input_audio"`
	}{t.model, "en", hints, audio{recording, format}})
	if err != nil {
		return "", err.Error(), transcriptionFailed
	}

	ctx, cancel := context.WithTimeout(ctx, transcriptionLimit)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, t.address, bytes.NewReader(body))
	if err != nil {
		return "", err.Error(), transcriptionFailed
	}
	request.Header.Set("Authorization", "Bearer "+t.key)
	request.Header.Set("Content-Type", "application/json")
	client := http.Client{
		// A redirect would take the recording elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		return "", err.Error(), unanswered(err)
	}
	defer func() { _ = response.Body.Close() }()
	outcome = fmt.Sprintf("status %d", response.StatusCode)
	content, err := io.ReadAll(io.LimitReader(response.Body, maxTranscription))
	if err != nil {
		return "", fmt.Sprintf("%s, then %v", outcome, err), unanswered(err)
	}

	var result struct {
		Text  *string `json:"text"`
		Error struct {
			Metadata struct {
				LimitSource string `json:"limit_source"`
			} `json:"metadata"`
		} `json:"error"`
	}
	parseErr := json.Unmarshal(content, &result)
	switch {
	case response.StatusCode == http.StatusUnauthorized:
		return "", outcome, keyRefused
	case response.StatusCode == http.StatusPaymentRequired,
		response.StatusCode == http.StatusForbidden && result.Error.Metadata.LimitSource == "openrouter_key_limit":
		return "", outcome, creditUsed
	case response.StatusCode == http.StatusRequestTimeout, response.StatusCode == http.StatusGatewayTimeout:
		return "", outcome, transcriptionLate
	case response.StatusCode != http.StatusOK:
		return "", outcome, transcriptionFailed
	case parseErr != nil || result.Text == nil:
		return "", outcome + " without a text", transcriptionFailed
	}
	return strings.TrimSpace(*result.Text), outcome, nil
}

// unanswered returns the refusal for a request to OpenRouter that got no answer.
func unanswered(err error) refusal {
	// The limits for the connection are shorter than that for the answer.
	var failure net.Error
	if errors.As(err, &failure) && failure.Timeout() {
		return transcriptionLate
	}
	return transcriptionFailed
}
