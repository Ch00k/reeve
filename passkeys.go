package main

import (
	"bytes"
	"container/list"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// attemptLifetime is how long the browser can take to enrol a passkey or to sign
// in with one.
const attemptLifetime = 5 * time.Minute

// maxAttempts limits the unfinished attempts in memory, as anyone can begin to sign
// in. They take about 25 MB at most.
const maxAttempts = 50_000

// The refusals of an enrolment or a sign-in, besides errLinkInvalid. Any other
// error is a failure of this computer.
var (
	errAttemptOver = errors.New("the attempt has expired or was already finished")
	errNotVerified = errors.New("the passkey could not be verified")
)

// passkeySite enrols passkeys for one public address and signs in with them.
type passkeySite struct {
	relyingParty        *webauthn.WebAuthn
	enrolments, signIns attempts
}

// newPasskeySite fails if passkeys don't work for the host of the address, such
// as for an IP address. The options that go to the browser name only that host.
func newPasskeySite(address *url.URL) (*passkeySite, error) {
	host := strings.ToLower(address.Hostname())
	timeout := webauthn.TimeoutConfig{Enforce: true, Timeout: attemptLifetime, TimeoutUVD: attemptLifetime}
	relyingParty, err := webauthn.New(&webauthn.Config{
		RPID:                  host,
		RPDisplayName:         host,
		RPOrigins:             []string{address.Scheme + "://" + address.Host},
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			RequireResidentKey: protocol.ResidentKeyRequired(),
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			UserVerification:   protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
		// Nothing here uses extensions, so a browser may answer some unasked.
		ExtensionsUnsolicitedOutputPolicy: protocol.UnsolicitedOutputPolicyIgnore,
	})
	if err != nil {
		return nil, err
	}
	return &passkeySite{relyingParty: relyingParty}, nil
}

// beginEnrolment returns the options with which the browser creates a passkey, if
// the link with this token still works. They leave out devices that already have
// a passkey.
func (s *passkeySite) beginEnrolment(token string) (*protocol.CredentialCreation, error) {
	data, err := readPasskeys()
	if err != nil {
		return nil, err
	}
	linkHash := hashToken(token)
	if !data.Link.allows(linkHash) {
		return nil, errLinkInvalid
	}

	enrolled := make([]protocol.CredentialDescriptor, len(data.Passkeys))
	for i, key := range data.Passkeys {
		enrolled[i] = key.Credential.Descriptor()
		// A browser can ignore the entry if it reaches the device in another way.
		enrolled[i].Transport = nil
	}
	options, session, err := s.relyingParty.BeginRegistration(
		s.user([]byte(rand.Text())),
		webauthn.WithExclusions(enrolled),
	)
	if err != nil {
		return nil, err
	}
	s.enrolments.add(attempt{session: *session, linkHash: linkHash})
	return options, nil
}

// finishEnrolment stores the passkey that the browser created, and uses up the
// link.
func (s *passkeySite) finishEnrolment(response []byte) (passkey, error) {
	parsed, err := protocol.ParseCredentialCreationResponseBytes(response)
	if err != nil {
		return passkey{}, notVerified(err)
	}
	begun, err := s.enrolments.take(parsed.Response.CollectedClientData.Challenge)
	if err != nil {
		return passkey{}, err
	}
	userID := begun.session.UserID
	credential, err := s.relyingParty.CreateCredential(s.user(userID), begun.session, parsed)
	if err != nil {
		return passkey{}, notVerified(err)
	}

	enrolled := passkey{EnrolledAt: time.Now().UTC(), UserID: userID, Credential: *credential}
	err = changePasskeys(func(data *passkeyData) error {
		if !data.Link.allows(begun.linkHash) {
			return errLinkInvalid
		}
		if data.hasCredential(credential.ID) {
			return notVerified(errors.New("its ID is already enrolled"))
		}
		enrolled.Name = data.Link.Name
		data.Passkeys = append(data.Passkeys, enrolled)
		data.Link = nil
		return nil
	})
	if err != nil {
		return passkey{}, err
	}
	return enrolled, nil
}

// beginSignIn returns the options with which the browser signs in with any of
// its passkeys for the site.
func (s *passkeySite) beginSignIn() (*protocol.CredentialAssertion, error) {
	options, session, err := s.relyingParty.BeginDiscoverableLogin()
	if err != nil {
		return nil, err
	}
	s.signIns.add(attempt{session: *session})
	return options, nil
}

// finishSignIn returns the enrolled passkey that the browser signed in with. It
// leaves the passkey file alone, so that it can't bring back a passkey that is
// revoked at the same time.
func (s *passkeySite) finishSignIn(response []byte) (passkey, error) {
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return passkey{}, notVerified(err)
	}
	begun, err := s.signIns.take(parsed.Response.CollectedClientData.Challenge)
	if err != nil {
		return passkey{}, err
	}
	data, err := readPasskeys()
	if err != nil {
		return passkey{}, err
	}

	var used passkey
	_, err = s.relyingParty.ValidateDiscoverableLogin(func(id, userID []byte) (webauthn.User, error) {
		for _, key := range data.Passkeys {
			if bytes.Equal(key.Credential.ID, id) && bytes.Equal(key.UserID, userID) {
				used = key
				return s.user(userID, key.Credential), nil
			}
		}
		return nil, errors.New("it is not enrolled")
	}, begun.session, parsed)
	if err != nil {
		return passkey{}, notVerified(err)
	}
	return used, nil
}

// notVerified adds the cause that go-webauthn leaves out of the text of its errors.
func notVerified(err error) error {
	var refusal *protocol.Error
	if errors.As(err, &refusal) && refusal.DevInfo != "" {
		return fmt.Errorf("%w: %w: %s", errNotVerified, err, refusal.DevInfo)
	}
	return fmt.Errorf("%w: %w", errNotVerified, err)
}

// attempt is what an enrolment or a sign-in needs between its begin and its end.
type attempt struct {
	session  webauthn.SessionData
	linkHash []byte // only of an enrolment
}

func (a attempt) isExpired() bool {
	return !time.Now().Before(a.session.Expires)
}

// attempts holds the attempts that the browser has not finished, by the random
// challenge that its response has to repeat. Adding one removes those that have expired,
// without a look at the others.
type attempts struct {
	mutex       sync.Mutex
	byChallenge map[string]*list.Element
	// oldestFirst has the attempts in the order in which they began and expire.
	oldestFirst list.List
}

// add drops the oldest attempts to make room. Whoever floods the site with them so
// gets in the way of a sign-in only while the flood lasts, and a refusal would keep
// everyone out until the attempts expire.
func (a *attempts) add(begun attempt) {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	for oldest := a.oldestFirst.Front(); oldest != nil; oldest = a.oldestFirst.Front() {
		if a.oldestFirst.Len() < maxAttempts && !oldest.Value.(attempt).isExpired() {
			break
		}
		a.remove(oldest)
	}
	if a.byChallenge == nil {
		a.byChallenge = map[string]*list.Element{}
	}
	a.byChallenge[begun.session.Challenge] = a.oldestFirst.PushBack(begun)
}

// take removes the attempt that it returns, so that it can be finished only once.
func (a *attempts) take(challenge string) (attempt, error) {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	element, found := a.byChallenge[challenge]
	if !found {
		return attempt{}, errAttemptOver
	}
	begun := a.remove(element)
	if begun.isExpired() {
		return attempt{}, errAttemptOver
	}
	return begun, nil
}

func (a *attempts) remove(element *list.Element) attempt {
	begun := a.oldestFirst.Remove(element).(attempt)
	delete(a.byChallenge, begun.session.Challenge)
	return begun
}

// user is the user that a passkey belongs to for the browser and go-webauthn,
// named after the host.
func (s *passkeySite) user(id []byte, credentials ...webauthn.Credential) passkeyUser {
	return passkeyUser{id, s.relyingParty.Config.RPID, credentials}
}

type passkeyUser struct {
	id          []byte
	host        string
	credentials []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte                         { return u.id }
func (u passkeyUser) WebAuthnName() string                       { return u.host }
func (u passkeyUser) WebAuthnDisplayName() string                { return u.host }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }
