package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
)

// testSite returns a site without attempts, as after a start of the web mode.
func testSite(t *testing.T) *passkeySite {
	t.Helper()
	site, err := newPasskeySite(&url.URL{Scheme: "https", Host: "agents.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	return site
}

func createTestLink(t *testing.T, name string) (token string) {
	t.Helper()
	token, err := createEnrolmentLink(name)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func beginTestEnrolment(t *testing.T, site *passkeySite, token string) *protocol.CredentialCreation {
	t.Helper()
	options, err := site.beginEnrolment(token)
	if err != nil {
		t.Fatal(err)
	}
	return options
}

func beginTestSignIn(t *testing.T, site *passkeySite) *protocol.CredentialAssertion {
	t.Helper()
	options, err := site.beginSignIn()
	if err != nil {
		t.Fatal(err)
	}
	return options
}

// enrolTestDevice returns a device whose passkey is enrolled with this name.
func enrolTestDevice(t *testing.T, site *passkeySite, name string) *testDevice {
	t.Helper()
	device := newTestDevice(t)
	options := beginTestEnrolment(t, site, createTestLink(t, name))
	enrolled, err := site.finishEnrolment(device.create(t, options))
	if err != nil {
		t.Fatal(err)
	}
	if enrolled.Name != name || !bytes.Equal(enrolled.Credential.ID, device.id) {
		t.Fatalf("enrolled %q with ID %q", enrolled.Name, enrolled.Credential.ID)
	}
	return device
}

// expectRefusal checks that an attempt was refused for this reason, and not
// because something failed.
func expectRefusal(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("got the error %v, want %v", got, want)
	}
}

func expectPasskeys(t *testing.T, names ...string) {
	t.Helper()
	data, err := readPasskeys()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, key := range data.Passkeys {
		got = append(got, key.Name)
	}
	if strings.Join(got, ",") != strings.Join(names, ",") {
		t.Errorf("the passkeys are %q, want %q", got, names)
	}
}

// A synced passkey signs in after a restart, when its record comes from the file,
// and repeatedly, without a change to the file.
func TestSignIn(t *testing.T) {
	stateHome(t)
	phone := enrolTestDevice(t, testSite(t), "phone")
	enrolTestDevice(t, testSite(t), "tablet")
	before := passkeyFileContent(t)

	site := testSite(t)
	for range 2 {
		used, err := site.finishSignIn(phone.sign(t, beginTestSignIn(t, site)))
		if err != nil {
			t.Fatal(err)
		}
		if used.Name != "phone" || !bytes.Equal(used.Credential.ID, phone.id) {
			t.Errorf("signed in with %q and ID %q", used.Name, used.Credential.ID)
		}
	}
	if after := passkeyFileContent(t); after != before {
		t.Errorf("a sign-in changed the file from\n%s\nto\n%s", before, after)
	}
}

// Passkeys work on the address for tests, which has no TLS and a port.
func TestSignInOnLocalhost(t *testing.T) {
	stateHome(t)
	site, err := newPasskeySite(&url.URL{Scheme: "http", Host: "localhost:7433"})
	if err != nil {
		t.Fatal(err)
	}
	device := newTestDevice(t)
	device.origin = "http://localhost:7433"
	options := beginTestEnrolment(t, site, createTestLink(t, "laptop"))
	if _, err := site.finishEnrolment(device.create(t, options)); err != nil {
		t.Fatal(err)
	}
	if _, err := site.finishSignIn(device.sign(t, beginTestSignIn(t, site))); err != nil {
		t.Error(err)
	}

	device.origin = "http://localhost:8080"
	_, err = site.finishSignIn(device.sign(t, beginTestSignIn(t, site)))
	expectRefusal(t, err, errNotVerified)
}

// An address can have the default port, which browsers leave out.
func TestDefaultPort(t *testing.T) {
	stateHome(t)
	site, err := newPasskeySite(&url.URL{Scheme: "https", Host: "agents.example.com:443"})
	if err != nil {
		t.Fatal(err)
	}
	phone := enrolTestDevice(t, site, "phone")
	if _, err := site.finishSignIn(phone.sign(t, beginTestSignIn(t, site))); err != nil {
		t.Error(err)
	}
}

// A browser can answer extensions that the options don't ask for.
func TestUnrequestedExtensions(t *testing.T) {
	stateHome(t)
	site := testSite(t)
	device := newTestDevice(t)
	device.extensions = map[string]any{"credProps": map[string]any{"rk": true}, "appid": false, "other": 1}
	options := beginTestEnrolment(t, site, createTestLink(t, "phone"))
	if _, err := site.finishEnrolment(device.create(t, options)); err != nil {
		t.Fatal(err)
	}
	if _, err := site.finishSignIn(device.sign(t, beginTestSignIn(t, site))); err != nil {
		t.Error(err)
	}
}

// Each change to what an enrolled device answers makes the sign-in fail.
func TestSignInRefusesOtherAnswers(t *testing.T) {
	stateHome(t)
	site := testSite(t)
	phone := enrolTestDevice(t, site, "phone")
	tablet := enrolTestDevice(t, site, "tablet")

	for name, change := range map[string]func(*testDevice){
		"no user verification": func(d *testDevice) { d.flags &^= protocol.FlagUserVerified },
		"no user presence":     func(d *testDevice) { d.flags &^= protocol.FlagUserPresent },
		"no longer synced":     func(d *testDevice) { d.flags &^= protocol.FlagBackupEligible | protocol.FlagBackupState },
		"another origin":       func(d *testDevice) { d.origin = "https://agents.example.net" },
		"a subdomain":          func(d *testDevice) { d.origin = "https://x.agents.example.com" },
		"no TLS":               func(d *testDevice) { d.origin = "http://agents.example.com" },
		"in a frame":           func(d *testDevice) { d.crossOrigin = true },
		"another site's key":   func(d *testDevice) { d.relyingParty = "example.com" },
		"another private key":  func(d *testDevice) { d.key = tablet.key },
		"another ID":           func(d *testDevice) { d.id = tablet.id },
		"another user":         func(d *testDevice) { d.userID = tablet.userID },
		"no user":              func(d *testDevice) { d.userID = nil },
		"unknown passkey":      func(d *testDevice) { d.id, d.userID = []byte("other"), []byte("other") },
	} {
		t.Run(name, func(t *testing.T) {
			device := *phone
			change(&device)
			_, err := site.finishSignIn(device.sign(t, beginTestSignIn(t, site)))
			expectRefusal(t, err, errNotVerified)
		})
	}

	if _, err := site.finishSignIn(phone.sign(t, beginTestSignIn(t, site))); err != nil {
		t.Errorf("the unchanged device: %v", err)
	}
}

// A passkey that is revoked during a sign-in no longer signs in, and a new one
// with its name is another passkey.
func TestRevokedPasskey(t *testing.T) {
	stateHome(t)
	site := testSite(t)
	phone := enrolTestDevice(t, site, "phone")
	enrolTestDevice(t, site, "tablet")
	answer := phone.sign(t, beginTestSignIn(t, site))
	expectEnrolled(t, phone, true)

	if err := revokePasskey("phone"); err != nil {
		t.Fatal(err)
	}
	expectPasskeys(t, "tablet")
	_, err := site.finishSignIn(answer)
	expectRefusal(t, err, errNotVerified)

	enrolTestDevice(t, site, "phone")
	expectEnrolled(t, phone, false)
	if err := revokePasskey("laptop"); err == nil || err.Error() != `there is no passkey named "laptop"` {
		t.Errorf("revoking an unknown passkey: %v", err)
	}
	expectPasskeys(t, "tablet", "phone")
}

func expectEnrolled(t *testing.T, device *testDevice, want bool) {
	t.Helper()
	if got, err := isEnrolled(device.id); err != nil || got != want {
		t.Errorf("isEnrolled: %v, %v, want %v", got, err, want)
	}
}

// An attempt is used up by the first answer, also by one that is refused.
func TestRepeatedAttempt(t *testing.T) {
	stateHome(t)
	site := testSite(t)
	device := newTestDevice(t)

	enrolment := beginTestEnrolment(t, site, createTestLink(t, "phone"))
	unverified := *device
	unverified.flags &^= protocol.FlagUserVerified
	_, err := site.finishEnrolment(unverified.create(t, enrolment))
	expectRefusal(t, err, errNotVerified)
	_, err = site.finishEnrolment(device.create(t, enrolment))
	expectRefusal(t, err, errAttemptOver)
	expectPasskeys(t)

	phone := enrolTestDevice(t, site, "phone")
	answer := phone.sign(t, beginTestSignIn(t, site))
	if _, err := site.finishSignIn(answer); err != nil {
		t.Fatal(err)
	}
	_, err = site.finishSignIn(answer)
	expectRefusal(t, err, errAttemptOver)

	signIn := beginTestSignIn(t, site)
	unverified = *phone
	unverified.flags &^= protocol.FlagUserVerified
	_, err = site.finishSignIn(unverified.sign(t, signIn))
	expectRefusal(t, err, errNotVerified)
	_, err = site.finishSignIn(phone.sign(t, signIn))
	expectRefusal(t, err, errAttemptOver)
}

// An attempt ends after 5 minutes, and is then no longer held in memory. An
// answer to another kind of attempt, or to none of this site, doesn't count.
func TestExpiredAttempt(t *testing.T) {
	stateHome(t)
	synctest.Test(t, func(t *testing.T) {
		site := testSite(t)
		phone := enrolTestDevice(t, site, "phone")
		tablet := newTestDevice(t)

		signIn, late := beginTestSignIn(t, site), beginTestSignIn(t, site)
		enrolment := beginTestEnrolment(t, site, createTestLink(t, "tablet"))
		time.Sleep(attemptLifetime - time.Second)
		if _, err := site.finishSignIn(phone.sign(t, signIn)); err != nil {
			t.Error(err)
		}
		time.Sleep(time.Second)
		_, err := site.finishSignIn(phone.sign(t, late))
		expectRefusal(t, err, errAttemptOver)
		_, err = site.finishEnrolment(tablet.create(t, enrolment))
		expectRefusal(t, err, errAttemptOver)
		if count := len(site.signIns.byChallenge) + len(site.enrolments.byChallenge); count != 0 {
			t.Errorf("%d attempts are still in memory", count)
		}

		enrolment = beginTestEnrolment(t, site, createTestLink(t, "tablet"))
		_, err = site.finishSignIn(phone.sign(t, enrolment))
		expectRefusal(t, err, errAttemptOver)
		_, err = site.finishEnrolment(tablet.create(t, beginTestSignIn(t, site)))
		expectRefusal(t, err, errAttemptOver)
		_, err = testSite(t).finishSignIn(phone.sign(t, beginTestSignIn(t, site)))
		expectRefusal(t, err, errAttemptOver)
		expectPasskeys(t, "phone")
	})
}

// Of too many attempts, only the last ones are kept, so that nobody is locked out.
// A finished one makes room.
func TestTooManyAttempts(t *testing.T) {
	stateHome(t)
	site := testSite(t)
	phone := enrolTestDevice(t, site, "phone")
	expectAttempts := func(want int) {
		t.Helper()
		if got, listed := len(site.signIns.byChallenge), site.signIns.oldestFirst.Len(); got != want || listed != want {
			t.Errorf("%d attempts are in memory and %d in their order, want %d", got, listed, want)
		}
	}
	dropped, kept := beginTestSignIn(t, site), beginTestSignIn(t, site)
	for range maxAttempts - 1 {
		beginTestSignIn(t, site)
	}
	expectAttempts(maxAttempts)

	_, err := site.finishSignIn(phone.sign(t, dropped))
	expectRefusal(t, err, errAttemptOver)
	if _, err := site.finishSignIn(phone.sign(t, kept)); err != nil {
		t.Error(err)
	}
	expectAttempts(maxAttempts - 1)
}

// A link works for 10 minutes, until its passkey is stored or another link is
// created.
func TestEnrolmentLink(t *testing.T) {
	stateHome(t)
	synctest.Test(t, func(t *testing.T) {
		site := testSite(t)
		for _, token := range []string{"", "unknown"} {
			_, err := site.beginEnrolment(token)
			expectRefusal(t, err, errLinkInvalid)
		}

		token := createTestLink(t, "phone")
		if strings.Contains(passkeyFileContent(t), token) {
			t.Error("the file holds the token of the link")
		}
		_, err := site.beginEnrolment(token + "x")
		expectRefusal(t, err, errLinkInvalid)

		time.Sleep(linkLifetime - time.Second)
		begun := beginTestEnrolment(t, site, token)
		time.Sleep(time.Second)
		_, err = site.beginEnrolment(token)
		expectRefusal(t, err, errLinkInvalid)
		_, err = site.finishEnrolment(newTestDevice(t).create(t, begun))
		expectRefusal(t, err, errLinkInvalid)
		expectPasskeys(t)

		replaced := createTestLink(t, "phone")
		begun = beginTestEnrolment(t, site, replaced)
		token = createTestLink(t, "tablet")
		_, err = site.beginEnrolment(replaced)
		expectRefusal(t, err, errLinkInvalid)
		_, err = site.finishEnrolment(newTestDevice(t).create(t, begun))
		expectRefusal(t, err, errLinkInvalid)
		expectPasskeys(t)

		begun = beginTestEnrolment(t, site, token)
		if _, err := site.finishEnrolment(newTestDevice(t).create(t, begun)); err != nil {
			t.Fatal(err)
		}
		_, err = site.beginEnrolment(token)
		expectRefusal(t, err, errLinkInvalid)
		expectPasskeys(t, "tablet")
	})
}

// Of several enrolments with one link that finish at the same time, one works.
func TestSimultaneousEnrolments(t *testing.T) {
	stateHome(t)
	site := testSite(t)
	token := createTestLink(t, "phone")
	var answers [][]byte
	for range 8 {
		answers = append(answers, newTestDevice(t).create(t, beginTestEnrolment(t, site, token)))
	}

	errs := make([]error, len(answers))
	var running sync.WaitGroup
	for i, answer := range answers {
		running.Go(func() { _, errs[i] = site.finishEnrolment(answer) })
	}
	running.Wait()

	enrolled := 0
	for _, err := range errs {
		if err == nil {
			enrolled++
		} else {
			expectRefusal(t, err, errLinkInvalid)
		}
	}
	if enrolled != 1 {
		t.Errorf("%d enrolments worked", enrolled)
	}
	expectPasskeys(t, "phone")
}

// An enrolment that is refused stores nothing, and its link still works.
func TestEnrolmentRefusesOtherAnswers(t *testing.T) {
	stateHome(t)
	site := testSite(t)
	phone := enrolTestDevice(t, site, "phone")
	token := createTestLink(t, "tablet")

	for name, change := range map[string]func(*testDevice){
		"no user verification": func(d *testDevice) { d.flags &^= protocol.FlagUserVerified },
		"another origin":       func(d *testDevice) { d.origin = "https://agents.example.net" },
		"another site's key":   func(d *testDevice) { d.relyingParty = "example.com" },
		"an enrolled ID":       func(d *testDevice) { d.id = phone.id },
	} {
		t.Run(name, func(t *testing.T) {
			device := newTestDevice(t)
			change(device)
			_, err := site.finishEnrolment(device.create(t, beginTestEnrolment(t, site, token)))
			expectRefusal(t, err, errNotVerified)
			expectPasskeys(t, "phone")
		})
	}
	beginTestEnrolment(t, site, token)
}

// Answers that are none are refused before they count as an attempt.
func TestUnreadableAnswers(t *testing.T) {
	stateHome(t)
	site := testSite(t)
	for _, answer := range []string{"", "{}", "null", "[]", "not JSON", `{"id":"AA","rawId":"AA","type":"public-key"}`} {
		_, err := site.finishSignIn([]byte(answer))
		expectRefusal(t, err, errNotVerified)
		_, err = site.finishEnrolment([]byte(answer))
		expectRefusal(t, err, errNotVerified)
	}
}

// The browser learns the host and the enrolled passkeys, and nothing of this
// program. It is asked for a passkey that it stores and that checks its user.
func TestOptions(t *testing.T) {
	stateHome(t)
	site := testSite(t)
	phone := enrolTestDevice(t, site, "phone")
	enrolment := beginTestEnrolment(t, site, createTestLink(t, "tablet"))
	again := beginTestEnrolment(t, site, createTestLink(t, "tablet"))
	signIn := beginTestSignIn(t, site)

	received := receive(t, enrolment).PublicKey
	host := "agents.example.com"
	if received.RelyingParty.ID != host || received.RelyingParty.Name != host ||
		received.User.Name != host || received.User.DisplayName != host {
		t.Errorf("the options name %+v and %+v", received.RelyingParty, received.User)
	}
	if len(received.Excluded) != 1 || received.Excluded[0].ID != encode(phone.id) ||
		len(received.Excluded[0].Transports) != 0 {
		t.Errorf("the options exclude %+v", received.Excluded)
	}
	if other := receive(
		t,
		again,
	).PublicKey; other.User.ID == received.User.ID ||
		other.Challenge == received.Challenge {
		t.Error("two enrolments have the same user or challenge")
	}

	for options, parts := range map[any][]string{
		enrolment: {
			`"userVerification":"required"`,
			`"residentKey":"required"`,
			`"requireResidentKey":true`,
			`"attestation":"none"`,
			`"timeout":300000`,
		},
		signIn: {`"userVerification":"required"`, `"rpId":"agents.example.com"`, `"timeout":300000`},
	} {
		content, err := json.Marshal(options)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.ReplaceAll(string(content), receive(t, options).PublicKey.Challenge, "")
		for _, part := range parts {
			if !strings.Contains(text, part) {
				t.Errorf("no %s in %s", part, text)
			}
		}
		for _, secret := range []string{"reeve", "phone", "tablet", "allowcredentials"} {
			if strings.Contains(strings.ToLower(text), secret) {
				t.Errorf("the options have %q: %s", secret, text)
			}
		}
	}
}

// Passkeys exist for hosts with a name only.
func TestPasskeySiteAddress(t *testing.T) {
	for address, works := range map[string]bool{
		"https://agents.example.com": true,
		"https://Agents.Example.com": true,
		"http://localhost:7433":      true,
		"https://192.0.2.1":          false,
		"https://[2001:db8::1]":      false,
	} {
		parsed, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		site, err := newPasskeySite(parsed)
		if (err == nil) != works {
			t.Errorf("%s: %v", address, err)
		}
		if err == nil && site.relyingParty.Config.RPID != strings.ToLower(parsed.Hostname()) {
			t.Errorf("%s has passkeys for %s", address, site.relyingParty.Config.RPID)
		}
	}
}

// With a file that can't be read, nobody signs in or enrols, and the error is not
// one of a refusal.
func TestDamagedFileRefusesAll(t *testing.T) {
	stateHome(t)
	site := testSite(t)
	phone := enrolTestDevice(t, site, "phone")
	token := createTestLink(t, "tablet")
	enrolment := newTestDevice(t).create(t, beginTestEnrolment(t, site, token))
	signIn := phone.sign(t, beginTestSignIn(t, site))
	path, err := passkeyPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"passkeys":[{"name"`), 0o600); err != nil {
		t.Fatal(err)
	}

	_, beginErr := site.beginEnrolment(token)
	_, enrolErr := site.finishEnrolment(enrolment)
	_, signInErr := site.finishSignIn(signIn)
	enrolled, enrolledErr := isEnrolled(phone.id)
	for _, err := range []error{beginErr, enrolErr, signInErr, enrolledErr} {
		if err == nil || !strings.Contains(err.Error(), "parse "+path) ||
			errors.Is(err, errNotVerified) || errors.Is(err, errLinkInvalid) || errors.Is(err, errAttemptOver) {
			t.Errorf("got the error %v", err)
		}
	}
	if enrolled {
		t.Error("the passkey counts as enrolled")
	}
}
