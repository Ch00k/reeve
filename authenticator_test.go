package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"slices"
	"testing"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
)

// The flags with which a phone answers after a look at its owner, for a passkey
// that it syncs.
const phoneFlags = protocol.FlagUserPresent | protocol.FlagUserVerified |
	protocol.FlagBackupEligible | protocol.FlagBackupState

// testDevice is a browser with one passkey, which answers as its fields say. It
// doesn't refuse what a real one would.
type testDevice struct {
	origin       string
	relyingParty string // the one of the options if empty
	crossOrigin  bool
	flags        protocol.AuthenticatorFlags
	key          *ecdsa.PrivateKey
	id, userID   []byte
	extensions   map[string]any // its answers, though the options ask for none
	uses         uint32
}

func newTestDevice(t *testing.T) *testDevice {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &testDevice{
		origin:     "https://agents.example.com",
		flags:      phoneFlags,
		key:        key,
		id:         []byte(rand.Text()),
		extensions: map[string]any{},
	}
}

// browserOptions is what the browser reads of the options, as they arrive there.
type browserOptions struct {
	PublicKey struct {
		Challenge    string `json:"challenge"`
		SignInParty  string `json:"rpId"`
		RelyingParty struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"rp"`
		User struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
		} `json:"user"`
		Excluded []struct {
			ID         string   `json:"id"`
			Transports []string `json:"transports"`
		} `json:"excludeCredentials"`
	} `json:"publicKey"`
}

func receive(t *testing.T, options any) browserOptions {
	t.Helper()
	content, err := json.Marshal(options)
	if err != nil {
		t.Fatal(err)
	}
	var received browserOptions
	if err := json.Unmarshal(content, &received); err != nil {
		t.Fatal(err)
	}
	return received
}

// create answers the options of an enrolment with the passkey of the device.
func (d *testDevice) create(t *testing.T, options any) []byte {
	t.Helper()
	received := receive(t, options).PublicKey
	userID, err := base64.RawURLEncoding.DecodeString(received.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	d.userID = userID

	point, err := d.key.PublicKey.Bytes() // 4, then X and Y
	if err != nil {
		t.Fatal(err)
	}
	publicKey, err := webauthncbor.Marshal(webauthncose.EC2PublicKeyData{
		PublicKeyData: webauthncose.PublicKeyData{
			KeyType:   int64(webauthncose.EllipticKey),
			Algorithm: int64(webauthncose.AlgES256),
		},
		Curve:  int64(webauthncose.P256),
		XCoord: point[1:33],
		YCoord: point[33:],
	})
	if err != nil {
		t.Fatal(err)
	}
	authenticatorData := slices.Concat(
		d.authenticatorData(received.RelyingParty.ID, protocol.FlagAttestedCredentialData),
		make([]byte, 16), // the model of the authenticator, unknown
		binary.BigEndian.AppendUint16(nil, uint16(len(d.id))),
		d.id,
		publicKey,
	)
	attestation, err := webauthncbor.Marshal(map[string]any{
		"fmt": "none", "attStmt": map[string]any{}, "authData": authenticatorData,
	})
	if err != nil {
		t.Fatal(err)
	}
	return d.respond(t, map[string]any{
		"clientDataJSON":    encode(d.clientData(t, "webauthn.create", received.Challenge)),
		"attestationObject": encode(attestation),
		"transports":        []string{"internal"},
	})
}

// sign answers the options of a sign-in with the passkey of the device.
func (d *testDevice) sign(t *testing.T, options any) []byte {
	t.Helper()
	received := receive(t, options).PublicKey
	d.uses++
	authenticatorData := d.authenticatorData(received.SignInParty, 0)
	clientData := d.clientData(t, "webauthn.get", received.Challenge)
	clientHash := sha256.Sum256(clientData)
	signed := sha256.Sum256(slices.Concat(authenticatorData, clientHash[:]))
	signature, err := ecdsa.SignASN1(rand.Reader, d.key, signed[:])
	if err != nil {
		t.Fatal(err)
	}
	return d.respond(t, map[string]any{
		"clientDataJSON":    encode(clientData),
		"authenticatorData": encode(authenticatorData),
		"signature":         encode(signature),
		"userHandle":        encode(d.userID),
	})
}

func (d *testDevice) authenticatorData(relyingParty string, added protocol.AuthenticatorFlags) []byte {
	if d.relyingParty != "" {
		relyingParty = d.relyingParty
	}
	party := sha256.Sum256([]byte(relyingParty))
	return binary.BigEndian.AppendUint32(append(party[:], byte(d.flags|added)), d.uses)
}

func (d *testDevice) clientData(t *testing.T, ceremony, challenge string) []byte {
	t.Helper()
	content, err := json.Marshal(map[string]any{
		"type": ceremony, "challenge": challenge, "origin": d.origin, "crossOrigin": d.crossOrigin,
	})
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func (d *testDevice) respond(t *testing.T, response map[string]any) []byte {
	t.Helper()
	content, err := json.Marshal(map[string]any{
		"id": encode(d.id), "rawId": encode(d.id), "type": "public-key", "response": response,
		"clientExtensionResults": d.extensions,
	})
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func encode(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}
