package main

import (
	"regexp"
	"strings"
	"testing"
)

// run returns what a command prints, and the text of its error.
func run(t *testing.T, name string, args ...string) (output, failure string) {
	t.Helper()
	var out strings.Builder
	if err := commands[name](args, &out); err != nil {
		failure = err.Error()
	}
	return out.String(), failure
}

// TestPasskeyCommands creates a link once the public address is known, lists the
// passkey that it enrols, and revokes it.
func TestPasskeyCommands(t *testing.T) {
	stateHome(t)
	if output, failure := run(t, "enroll", "my phone"); output != "" || !strings.Contains(failure, "reeve web -url") {
		t.Errorf("without an address: %q, error %q", output, failure)
	}
	if output, failure := run(t, "passkeys"); output != "No passkeys.\n" || failure != "" {
		t.Errorf("without passkeys: %q, error %q", output, failure)
	}

	err := changePasskeys(func(data *passkeyData) error {
		data.URL = "https://agents.example.com"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	output, failure := run(t, "enroll", "my phone")
	link := regexp.MustCompile(`\n\nhttps://agents\.example\.com/enroll#([A-Z2-7]{26})\n$`).FindStringSubmatch(output)
	if failure != "" || link == nil || !strings.Contains(output, "within 10 minutes") {
		t.Fatalf("%q, error %q", output, failure)
	}
	site := testSite(t)
	phone := newTestDevice(t)
	if _, err := site.finishEnrolment(phone.create(t, beginTestEnrolment(t, site, link[1]))); err != nil {
		t.Fatal(err)
	}

	output, _ = run(t, "passkeys")
	if !regexp.MustCompile(`^NAME      ENROLLED\nmy phone  \d{4}-\d\d-\d\d \d\d:\d\d\n$`).MatchString(output) {
		t.Errorf("listed %q", output)
	}
	if _, failure := run(t, "enroll", "my phone"); !strings.Contains(failure, "already a passkey") {
		t.Errorf("the same name again: error %q", failure)
	}
	if output, failure := run(
		t,
		"revoke",
		"my phone",
	); output != "The passkey \"my phone\" no longer works.\n" ||
		failure != "" {
		t.Errorf("revoked: %q, error %q", output, failure)
	}
	if _, failure := run(t, "revoke", "my phone"); !strings.Contains(failure, `no passkey named "my phone"`) {
		t.Errorf("revoked again: error %q", failure)
	}
	expectPasskeys(t)
}

// TestPasskeyArguments refuses an option as the name of a passkey.
func TestPasskeyArguments(t *testing.T) {
	stateHome(t)
	for _, line := range []string{
		"enroll", "enroll a b", "enroll -h", "enroll --name", "revoke", "revoke a b", "revoke -h", "passkeys a",
	} {
		words := strings.Fields(line)
		if output, failure := run(
			t,
			words[0],
			words[1:]...); output != "" ||
			!strings.HasPrefix(failure, "usage: reeve "+words[0]) {
			t.Errorf("%s: %q, error %q", line, output, failure)
		}
	}
}
