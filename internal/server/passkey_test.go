package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"
)

// ---------------------------------------------------------------- software authenticator

// softAuthenticator is a minimal ES256 platform authenticator: it makes
// discoverable credentials, always verifies the user and signs assertions. It
// is what a phone does behind Face ID, reduced to what the ceremonies check.
type softAuthenticator struct {
	t          *testing.T
	origin     string
	key        *ecdsa.PrivateKey
	credID     []byte
	userHandle []byte
	counter    uint32
}

func newSoftAuthenticator(t *testing.T, origin string) *softAuthenticator {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	_, _ = rand.Read(id)
	return &softAuthenticator{t: t, origin: origin, key: key, credID: id}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func unb64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("base64url %q: %v", s, err)
	}
	return b
}

// creationOptions and requestOptions are the parts of the server options the
// authenticator reads or the tests assert on.
type creationOptions struct {
	PublicKey struct {
		Challenge string `json:"challenge"`
		RP        struct {
			ID string `json:"id"`
		} `json:"rp"`
		User struct {
			ID string `json:"id"`
		} `json:"user"`
		Exclude []struct {
			ID string `json:"id"`
		} `json:"excludeCredentials"`
		Selection struct {
			ResidentKey      string `json:"residentKey"`
			UserVerification string `json:"userVerification"`
		} `json:"authenticatorSelection"`
		Attestation string `json:"attestation"`
	} `json:"publicKey"`
}

type requestOptions struct {
	PublicKey struct {
		Challenge        string `json:"challenge"`
		RPID             string `json:"rpId"`
		UserVerification string `json:"userVerification"`
		Allow            []any  `json:"allowCredentials"`
	} `json:"publicKey"`
}

func (a *softAuthenticator) clientData(typ, challenge string) []byte {
	b, err := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": a.origin, "crossOrigin": false})
	if err != nil {
		a.t.Fatal(err)
	}
	return b
}

func rpHash(rpID string) []byte {
	h := sha256.Sum256([]byte(rpID))
	return h[:]
}

// create answers navigator.credentials.create().
func (a *softAuthenticator) create(o creationOptions) map[string]any {
	a.t.Helper()
	a.userHandle = unb64(a.t, o.PublicKey.User.ID)
	x, y := a.key.PublicKey.X.FillBytes(make([]byte, 32)), a.key.PublicKey.Y.FillBytes(make([]byte, 32))
	cose, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
	if err != nil {
		a.t.Fatal(err)
	}
	const flagsUPUVAT = 0x01 | 0x04 | 0x40
	auth := append([]byte{}, rpHash(o.PublicKey.RP.ID)...)
	auth = append(auth, flagsUPUVAT)
	auth = binary.BigEndian.AppendUint32(auth, a.counter)
	auth = append(auth, make([]byte, 16)...) // AAGUID
	auth = binary.BigEndian.AppendUint16(auth, uint16(len(a.credID)))
	auth = append(auth, a.credID...)
	auth = append(auth, cose...)
	att, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": auth})
	if err != nil {
		a.t.Fatal(err)
	}
	return map[string]any{
		"id": b64(a.credID), "rawId": b64(a.credID), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64(a.clientData("webauthn.create", o.PublicKey.Challenge)),
			"attestationObject": b64(att),
			"transports":        []string{"internal"},
		},
		"clientExtensionResults": map[string]any{},
	}
}

// get answers navigator.credentials.get().
func (a *softAuthenticator) get(o requestOptions) map[string]any {
	a.t.Helper()
	a.counter++
	const flagsUPUV = 0x01 | 0x04
	auth := append([]byte{}, rpHash(o.PublicKey.RPID)...)
	auth = append(auth, flagsUPUV)
	auth = binary.BigEndian.AppendUint32(auth, a.counter)
	cd := a.clientData("webauthn.get", o.PublicKey.Challenge)
	cdHash := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, auth...), cdHash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, a.key, digest[:])
	if err != nil {
		a.t.Fatal(err)
	}
	return map[string]any{
		"id": b64(a.credID), "rawId": b64(a.credID), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64(cd),
			"authenticatorData": b64(auth),
			"signature":         b64(sig),
			"userHandle":        b64(a.userHandle),
		},
		"clientExtensionResults": map[string]any{},
	}
}

// ---------------------------------------------------------------- helpers

// passkeyEnv is an environment whose public URL is a hostname (the library
// refuses IP addresses as relying party IDs) pointing at the test server.
func passkeyEnv(t *testing.T) (*env, string) {
	t.Helper()
	e := newEnv(t)
	u, err := url.Parse(e.ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	origin := "http://localhost:" + u.Port()
	e.srv.cfg.PublicURL = origin
	return e, origin
}

// newClient is a browser with its own cookie jar.
func (e *env) newClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 10 * time.Second}
}

type ceremonyReply[O any] struct {
	Ceremony string `json:"ceremony"`
	Options  O      `json:"options"`
}

// registerPasskey runs the whole registration ceremony as the signed-in user
// of c and returns the final HTTP status and body.
func (e *env) registerPasskey(c *http.Client, a *softAuthenticator, label string) (int, PasskeyView) {
	e.t.Helper()
	var begin ceremonyReply[creationOptions]
	if st := e.callWith(c, "POST", "/api/passkeys/register/begin", map[string]string{"label": label}, &begin, nil); st != http.StatusOK {
		e.t.Fatalf("register begin: status %d", st)
	}
	var fin struct {
		Passkey       PasskeyView `json:"passkey"`
		Passkeys      int         `json:"passkeys"`
		PasswordLogin bool        `json:"passwordLogin"`
		Error         string      `json:"error"`
	}
	st := e.callWith(c, "POST", "/api/passkeys/register/finish",
		map[string]any{"ceremony": begin.Ceremony, "credential": a.create(begin.Options)}, &fin, nil)
	return st, fin.Passkey
}

// passkeyLogin runs the sign-in ceremony on client c.
func (e *env) passkeyLogin(c *http.Client, a *softAuthenticator) int {
	e.t.Helper()
	var begin ceremonyReply[requestOptions]
	if st := e.callWith(c, "POST", "/api/login/passkey/begin", nil, &begin, nil); st != http.StatusOK {
		e.t.Fatalf("login begin: status %d", st)
	}
	return e.callWith(c, "POST", "/api/login/passkey/finish",
		map[string]any{"ceremony": begin.Ceremony, "credential": a.get(begin.Options)}, nil, nil)
}

func (e *env) sessionOf(c *http.Client) (user *User, passkeys int, passwordLogin bool) {
	e.t.Helper()
	var s struct {
		User          *User `json:"user"`
		Passkeys      int   `json:"passkeys"`
		PasswordLogin bool  `json:"passwordLogin"`
	}
	if st := e.callWith(c, "GET", "/api/session", nil, &s, nil); st != http.StatusOK {
		e.t.Fatalf("session: status %d", st)
	}
	return s.User, s.Passkeys, s.PasswordLogin
}

func (e *env) passwordLogin(c *http.Client, email, password string) int {
	return e.callWith(c, "POST", "/api/login", map[string]string{"email": email, "password": password}, nil, nil)
}

// ---------------------------------------------------------------- tests

func TestPasskeyRegisterAndLogin(t *testing.T) {
	e, origin := passkeyEnv(t)
	me := e.setup()
	if u, n, pw := e.sessionOf(e.http); u == nil || n != 0 || !pw {
		t.Fatalf("fresh account: user=%v passkeys=%d passwordLogin=%v", u, n, pw)
	}

	// The options ask for a discoverable credential with user verification.
	var begin ceremonyReply[creationOptions]
	e.mustCall("POST", "/api/passkeys/register/begin", map[string]string{"label": "Phone"}, &begin)
	pk := begin.Options.PublicKey
	if pk.RP.ID != "localhost" || pk.Selection.ResidentKey != "required" || pk.Selection.UserVerification != "required" || pk.Attestation != "none" {
		t.Fatalf("registration options: %+v", pk)
	}
	if string(unb64(t, pk.User.ID)) != me.ID {
		t.Error("the user handle must be the account id")
	}

	phone := newSoftAuthenticator(t, origin)
	st, view := e.registerPasskey(e.http, phone, "Phone")
	if st != http.StatusOK || view.Label != "Phone" || view.CreatedAt == 0 || view.LastUsedAt != 0 {
		t.Fatalf("register: status %d view %+v", st, view)
	}
	if _, n, pw := e.sessionOf(e.http); n != 1 || !pw {
		t.Fatalf("after registering: passkeys=%d passwordLogin=%v", n, pw)
	}

	// A second ceremony excludes the credential that exists.
	e.mustCall("POST", "/api/passkeys/register/begin", map[string]string{"label": "again"}, &begin)
	if len(begin.Options.PublicKey.Exclude) != 1 || begin.Options.PublicKey.Exclude[0].ID != b64(phone.credID) {
		t.Errorf("excludeCredentials = %+v", begin.Options.PublicKey.Exclude)
	}

	// Sign in with no username, from a browser without a session.
	e.clock.Advance(time.Hour)
	browser := e.newClient()
	var lb ceremonyReply[requestOptions]
	e.callWith(browser, "POST", "/api/login/passkey/begin", nil, &lb, nil)
	if lb.Options.PublicKey.UserVerification != "required" || len(lb.Options.PublicKey.Allow) != 0 {
		t.Fatalf("login options must be discoverable with required verification: %+v", lb.Options.PublicKey)
	}
	if st := e.callWith(browser, "POST", "/api/login/passkey/finish",
		map[string]any{"ceremony": lb.Ceremony, "credential": phone.get(lb.Options)}, nil, nil); st != http.StatusOK {
		t.Fatalf("passkey sign-in: status %d", st)
	}
	if u, n, _ := e.sessionOf(browser); u == nil || u.ID != me.ID || n != 1 {
		t.Fatalf("session after passkey sign-in: user=%v passkeys=%d", u, n)
	}
	// The ceremony is single use: replaying the same answer fails.
	if st := e.callWith(e.newClient(), "POST", "/api/login/passkey/finish",
		map[string]any{"ceremony": lb.Ceremony, "credential": phone.get(lb.Options)}, nil, nil); st != http.StatusBadRequest {
		t.Errorf("replayed ceremony: want 400, got %d", st)
	}

	var list []PasskeyView
	e.callWith(browser, "GET", "/api/passkeys", nil, &list, nil)
	if len(list) != 1 || list[0].LastUsedAt != ms(e.clock.Now()) {
		t.Fatalf("list after sign-in: %+v", list)
	}

	// An authenticator the server has never seen is refused.
	if st := e.passkeyLogin(e.newClient(), func() *softAuthenticator {
		a := newSoftAuthenticator(t, origin)
		a.userHandle = []byte(me.ID)
		return a
	}()); st != http.StatusUnauthorized {
		t.Errorf("unknown credential: want 401, got %d", st)
	}
	// So is a signature made for a different origin.
	evil := *phone
	evil.origin = "http://evil.example"
	if st := e.passkeyLogin(e.newClient(), &evil); st != http.StatusUnauthorized {
		t.Errorf("wrong origin: want 401, got %d", st)
	}
	// And a counter that goes backwards (cloned authenticator).
	cl := *phone
	cl.counter = 0
	if st := e.passkeyLogin(e.newClient(), &cl); st != http.StatusUnauthorized {
		t.Errorf("stale counter: want 401, got %d", st)
	}
}

func TestPasskeyEndpointsNeedASession(t *testing.T) {
	e, _ := passkeyEnv(t)
	for _, c := range [][2]string{
		{"GET", "/api/passkeys"}, {"POST", "/api/passkeys/register/begin"}, {"POST", "/api/passkeys/register/finish"},
		{"DELETE", "/api/passkeys/x"}, {"PUT", "/api/account/password-login"}, {"POST", "/api/invites"},
		{"POST", "/api/users/x/reset-login"}, {"GET", "/api/audit"},
	} {
		if st := e.call(c[0], c[1], map[string]string{}, nil); st != http.StatusUnauthorized {
			t.Errorf("%s %s without a session: want 401, got %d", c[0], c[1], st)
		}
	}
}

func TestPasskeysNeedAHostname(t *testing.T) {
	e := newEnv(t) // 127.0.0.1: not a valid relying party ID
	e.setup()
	if st := e.call("POST", "/api/passkeys/register/begin", map[string]string{"label": "x"}, nil); st != http.StatusBadRequest {
		t.Errorf("register begin on an IP address: want 400, got %d", st)
	}
	if st := e.call("POST", "/api/login/passkey/begin", nil, nil); st != http.StatusBadRequest {
		t.Errorf("login begin on an IP address: want 400, got %d", st)
	}
}

func TestRegistrationCeremonyRules(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.setup()
	a := newSoftAuthenticator(t, origin)

	// Garbage and unknown ceremonies.
	if st := e.call("POST", "/api/passkeys/register/finish", map[string]any{"ceremony": "nope", "credential": map[string]any{}}, nil); st != http.StatusBadRequest {
		t.Errorf("unknown ceremony: want 400, got %d", st)
	}
	if st := e.call("POST", "/api/passkeys/register/begin", map[string]string{"label": strings.Repeat("x", 41)}, nil); st != http.StatusBadRequest {
		t.Errorf("long label: want 400, got %d", st)
	}

	// An expired ceremony.
	var begin ceremonyReply[creationOptions]
	e.mustCall("POST", "/api/passkeys/register/begin", map[string]string{"label": ""}, &begin)
	e.clock.Advance(ceremonyTTL + time.Second)
	if st := e.call("POST", "/api/passkeys/register/finish", map[string]any{"ceremony": begin.Ceremony, "credential": a.create(begin.Options)}, nil); st != http.StatusBadRequest {
		t.Errorf("expired ceremony: want 400, got %d", st)
	}

	// A ceremony started by one parent cannot be finished by another.
	var mine ceremonyReply[creationOptions]
	e.mustCall("POST", "/api/passkeys/register/begin", map[string]string{"label": "mine"}, &mine)
	other := e.addParent("Sam", "sam@example.com")
	if st := e.callWith(other, "POST", "/api/passkeys/register/finish", map[string]any{"ceremony": mine.Ceremony, "credential": a.create(mine.Options)}, nil, nil); st != http.StatusBadRequest {
		t.Errorf("another parent's ceremony: want 400, got %d", st)
	}

	// A response for the wrong challenge or origin does not verify.
	e.mustCall("POST", "/api/passkeys/register/begin", map[string]string{"label": "x"}, &begin)
	bad := *a
	bad.origin = "http://evil.example"
	if st := e.call("POST", "/api/passkeys/register/finish", map[string]any{"ceremony": begin.Ceremony, "credential": bad.create(begin.Options)}, nil); st != http.StatusBadRequest {
		t.Errorf("wrong origin: want 400, got %d", st)
	}

	// Registering the same credential twice is a conflict; the label defaults.
	if st, v := e.registerPasskey(e.http, a, ""); st != http.StatusOK || v.Label != "Passkey" {
		t.Fatalf("register: %d %+v", st, v)
	}
	if st, _ := e.registerPasskey(e.http, a, "dup"); st != http.StatusConflict {
		t.Errorf("duplicate credential: want 409, got %d", st)
	}
}

// addParent creates a second parent with a password through the legacy
// endpoint and returns a signed-in client for them.
// confirm re-enters the password on client c, the step-up that actions which
// create a way into the account ask for once a sign-in is older than ten minutes.
func (e *env) confirm(c *http.Client) int {
	e.t.Helper()
	return e.callWith(c, "POST", "/api/reauth", map[string]string{"password": testPassword}, nil, nil)
}

func (e *env) addParent(name, email string) *http.Client {
	e.t.Helper()
	e.confirm(e.http) // a parent whose password sign-in is off confirms differently; the session is then still fresh
	e.mustCall("POST", "/api/users", map[string]string{"name": name, "email": email, "password": testPassword}, nil)
	c := e.newClient()
	if st := e.passwordLogin(c, email, testPassword); st != http.StatusOK {
		e.t.Fatalf("sign in as %s: %d", email, st)
	}
	return c
}

func TestPasswordSignInSwitch(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.setup()
	put := func(body map[string]any) int { return e.call("PUT", "/api/account/password-login", body, nil) }

	if st := put(map[string]any{"enabled": false}); st != http.StatusConflict {
		t.Fatalf("turning it off without a passkey: want 409, got %d", st)
	}
	a := newSoftAuthenticator(t, origin)
	if st, _ := e.registerPasskey(e.http, a, "Phone"); st != http.StatusOK {
		t.Fatalf("register: %d", st)
	}
	if st := put(map[string]any{"enabled": false}); st != http.StatusOK {
		t.Fatalf("turning it off: %d", st)
	}
	if _, n, pw := e.sessionOf(e.http); n != 1 || pw {
		t.Fatalf("session state: passkeys=%d passwordLogin=%v", n, pw)
	}

	// The password no longer signs in, and says the same as a wrong one.
	var wrong, off struct{ Error string }
	e.callWith(e.newClient(), "POST", "/api/login", map[string]string{"email": "alex@example.com", "password": "not the password"}, &wrong, nil)
	if st := e.callWith(e.newClient(), "POST", "/api/login", map[string]string{"email": "alex@example.com", "password": testPassword}, &off, nil); st != http.StatusUnauthorized {
		t.Fatalf("password sign-in while off: want 401, got %d", st)
	}
	if off.Error == "" || off.Error != wrong.Error {
		t.Errorf("answers differ: %q vs %q", off.Error, wrong.Error)
	}
	if st := e.call("POST", "/api/password", map[string]string{"current": testPassword, "next": "another long secret"}, nil); st != http.StatusConflict {
		t.Errorf("changing the password while it is off: want 409, got %d", st)
	}
	if st := e.passkeyLogin(e.newClient(), a); st != http.StatusOK {
		t.Fatalf("passkey sign-in while password is off: %d", st)
	}

	// Turning it on needs a new password, which then works; the old one does not.
	if st := put(map[string]any{"enabled": true}); st != http.StatusBadRequest {
		t.Errorf("turning it on without a password: want 400, got %d", st)
	}
	if st := put(map[string]any{"enabled": true, "password": "short"}); st != http.StatusBadRequest {
		t.Errorf("turning it on with a short password: want 400, got %d", st)
	}
	if st := put(map[string]any{"enabled": true, "password": "a brand new secret"}); st != http.StatusOK {
		t.Fatalf("turning it on: %d", st)
	}
	if st := e.passwordLogin(e.newClient(), "alex@example.com", testPassword); st != http.StatusUnauthorized {
		t.Errorf("old password: want 401, got %d", st)
	}
	if st := e.passwordLogin(e.newClient(), "alex@example.com", "a brand new secret"); st != http.StatusOK {
		t.Errorf("new password: want 200, got %d", st)
	}
}

func TestCannotRemoveLastPasskeyWhilePasswordIsOff(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.setup()
	first, second := newSoftAuthenticator(t, origin), newSoftAuthenticator(t, origin)
	_, p1 := e.registerPasskey(e.http, first, "Phone")
	_, p2 := e.registerPasskey(e.http, second, "Laptop")
	e.mustCall("PUT", "/api/account/password-login", map[string]any{"enabled": false}, nil)

	if st := e.call("DELETE", "/api/passkeys/"+p1.ID, nil, nil); st != http.StatusOK {
		t.Fatalf("removing one of two: %d", st)
	}
	if st := e.call("DELETE", "/api/passkeys/"+p2.ID, nil, nil); st != http.StatusConflict {
		t.Fatalf("removing the last one while password is off: want 409, got %d", st)
	}
	if st := e.call("DELETE", "/api/passkeys/nope", nil, nil); st != http.StatusNotFound {
		t.Errorf("unknown passkey: want 404, got %d", st)
	}
	var list []PasskeyView
	e.mustCall("GET", "/api/passkeys", nil, &list)
	if len(list) != 1 || list[0].ID != p2.ID {
		t.Fatalf("remaining: %+v", list)
	}
	// With password sign-in back on the last passkey may go.
	e.mustCall("PUT", "/api/account/password-login", map[string]any{"enabled": true, "password": "a brand new secret"}, nil)
	if st := e.call("DELETE", "/api/passkeys/"+p2.ID, nil, nil); st != http.StatusOK {
		t.Errorf("removing the last one with password on: %d", st)
	}
	if st := e.passkeyLogin(e.newClient(), first); st != http.StatusUnauthorized {
		t.Errorf("a removed passkey must not sign in: got %d", st)
	}
}

func TestPasskeysAreOwnedByOneParent(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.setup()
	_, mine := e.registerPasskey(e.http, newSoftAuthenticator(t, origin), "Mine")
	other := e.addParent("Sam", "sam@example.com")
	var list []PasskeyView
	e.callWith(other, "GET", "/api/passkeys", nil, &list, nil)
	if len(list) != 0 {
		t.Errorf("another parent sees %d passkeys", len(list))
	}
	if st := e.callWith(other, "DELETE", "/api/passkeys/"+mine.ID, nil, nil, nil); st != http.StatusNotFound {
		t.Errorf("deleting another parent's passkey: want 404, got %d", st)
	}
}

func TestPasskeyLimit(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.setup()
	for i := range maxPasskeys {
		if st, _ := e.registerPasskey(e.http, newSoftAuthenticator(t, origin), "k"); st != http.StatusOK {
			t.Fatalf("passkey %d: %d", i, st)
		}
	}
	if st := e.call("POST", "/api/passkeys/register/begin", map[string]string{"label": "one more"}, nil); st != http.StatusConflict {
		t.Errorf("past the limit: want 409, got %d", st)
	}
}

func TestPasskeyLoginThrottle(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.setup()
	a := newSoftAuthenticator(t, origin)
	e.registerPasskey(e.http, a, "Phone")

	for i := range 5 {
		if st := e.call("POST", "/api/login/passkey/finish", map[string]any{"ceremony": "bogus", "credential": map[string]any{}}, nil); st != http.StatusBadRequest {
			t.Fatalf("failure %d: want 400, got %d", i, st)
		}
	}
	c := e.newClient()
	var begin ceremonyReply[requestOptions]
	if st := e.callWith(c, "POST", "/api/login/passkey/begin", nil, &begin, nil); st != http.StatusTooManyRequests {
		t.Fatalf("begin while locked: want 429, got %d", st)
	}
	// Even a valid answer is refused while the address is locked.
	if st := e.callWith(c, "POST", "/api/login/passkey/finish", map[string]any{"ceremony": begin.Ceremony, "credential": map[string]any{}}, nil, nil); st != http.StatusTooManyRequests {
		t.Fatalf("finish while locked: want 429, got %d", st)
	}
	e.clock.Advance(16 * time.Minute)
	if st := e.passkeyLogin(c, a); st != http.StatusOK {
		t.Fatalf("after the lock: %d", st)
	}
	// A success clears the count.
	for range 4 {
		e.call("POST", "/api/login/passkey/finish", map[string]any{"ceremony": "bogus", "credential": map[string]any{}}, nil)
	}
	if st := e.passkeyLogin(e.newClient(), a); st != http.StatusOK {
		t.Errorf("four failures then a success: %d", st)
	}
}

func TestPasskeyBeginIsRateLimited(t *testing.T) {
	e, _ := passkeyEnv(t)
	e.setup()
	for i := range 30 {
		if st := e.call("POST", "/api/login/passkey/begin", nil, nil); st != http.StatusOK {
			t.Fatalf("begin %d: %d", i, st)
		}
	}
	if st := e.call("POST", "/api/login/passkey/begin", nil, nil); st != http.StatusTooManyRequests {
		t.Errorf("31st begin: want 429, got %d", st)
	}
}

func TestCeremonyStoreIsBoundedAndSingleUse(t *testing.T) {
	c := newCeremonyStore()
	now := monday10
	first := c.put(ceremony{kind: "login"}, now)
	for i := 1; i < ceremonyCap+10; i++ {
		c.put(ceremony{kind: "login"}, now.Add(time.Duration(i)*time.Millisecond))
	}
	if len(c.m) > ceremonyCap {
		t.Fatalf("store holds %d ceremonies, cap is %d", len(c.m), ceremonyCap)
	}
	if _, ok := c.take(first, "login", now); ok {
		t.Error("the oldest ceremony must be evicted first")
	}
	id := c.put(ceremony{kind: "register"}, now)
	if _, ok := c.take(id, "login", now); ok {
		t.Error("a ceremony must not be usable as another kind")
	}
	id = c.put(ceremony{kind: "login"}, now)
	if _, ok := c.take(id, "login", now); !ok {
		t.Fatal("fresh ceremony not found")
	}
	if _, ok := c.take(id, "login", now); ok {
		t.Error("a ceremony must be single use")
	}
	id = c.put(ceremony{kind: "login"}, now)
	if _, ok := c.take(id, "login", now.Add(ceremonyTTL)); ok {
		t.Error("an expired ceremony must be refused")
	}
}

// ---------------------------------------------------------------- invitations

type inviteReply struct {
	URL       string `json:"url"`
	ExpiresAt int64  `json:"expiresAt"`
}

func (e *env) invite(name, email string) (inviteReply, string) {
	e.t.Helper()
	var r inviteReply
	body := map[string]string{"name": name}
	if email != "" {
		body["email"] = email
	}
	e.mustCall("POST", "/api/invites", body, &r)
	u, err := url.Parse(r.URL)
	if err != nil {
		e.t.Fatal(err)
	}
	return r, u.Query().Get("token")
}

func (e *env) inviteInfo(token string) InviteView {
	e.t.Helper()
	var v InviteView
	if st := e.callWith(e.newClient(), "GET", "/api/invites/"+url.PathEscape(token), nil, &v, nil); st != http.StatusOK {
		e.t.Fatalf("invite info: %d", st)
	}
	return v
}

func TestInviteLifecycle(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.setup()

	inv, token := e.invite("Sam", "sam@example.com")
	if !strings.HasPrefix(inv.URL, origin+"/join?token=") || len(token) < 40 {
		t.Fatalf("invite url %q", inv.URL)
	}
	if inv.ExpiresAt != ms(monday10.Add(24*time.Hour)) {
		t.Errorf("expiresAt = %d, want 24 hours out", inv.ExpiresAt)
	}
	var stored string
	if err := e.srv.store.db.QueryRow(`SELECT token_hash FROM invites`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == token || stored != hashToken(token) {
		t.Error("the token must be stored hashed")
	}

	if v := e.inviteInfo(token); !v.Valid || v.Name != "Sam" || v.Email != "sam@example.com" || v.Reset {
		t.Fatalf("info: %+v", v)
	}
	if v := e.inviteInfo("not-a-token"); v.Valid || v.Name != "" {
		t.Errorf("wrong token: %+v", v)
	}

	// Input errors do not use the invitation up.
	acc := func(c *http.Client, tok string, body map[string]string) (int, map[string]any) {
		var out map[string]any
		st := e.callWith(c, "POST", "/api/invites/"+tok+"/accept", body, &out, nil)
		return st, out
	}
	sam := e.newClient()
	for name, body := range map[string]map[string]string{
		"no name":        {"email": "sam@example.com", "password": testPassword},
		"bad email":      {"name": "Sam", "email": "nope", "password": testPassword},
		"short password": {"name": "Sam", "email": "sam@example.com", "password": "short"},
		"taken email":    {"name": "Sam", "email": "ALEX@example.com", "password": testPassword},
	} {
		if st, _ := acc(sam, token, body); st < 400 || st >= 500 {
			t.Errorf("%s: want a 4xx, got %d", name, st)
		}
	}
	if !e.inviteInfo(token).Valid {
		t.Fatal("a rejected acceptance must not consume the invitation")
	}

	st, out := acc(sam, token, map[string]string{"name": "Sam", "email": "Sam@Example.com", "password": testPassword})
	if st != http.StatusOK || out["passwordLogin"] != true {
		t.Fatalf("accept: %d %v", st, out)
	}
	if u, n, pw := e.sessionOf(sam); u == nil || u.Email != "sam@example.com" || n != 0 || !pw {
		t.Fatalf("session after accepting: %v %d %v", u, n, pw)
	}
	if st := e.passwordLogin(e.newClient(), "sam@example.com", testPassword); st != http.StatusOK {
		t.Errorf("new parent password sign-in: %d", st)
	}

	// Single use.
	if st, _ := acc(e.newClient(), token, map[string]string{"name": "Eve", "email": "eve@example.com", "password": testPassword}); st != http.StatusNotFound {
		t.Errorf("reused token: want 404, got %d", st)
	}
	if e.inviteInfo(token).Valid {
		t.Error("a used invitation must not be valid")
	}
	if st, _ := acc(e.newClient(), "wrong", map[string]string{"name": "Eve", "email": "eve@example.com", "password": testPassword}); st != http.StatusNotFound {
		t.Errorf("wrong token: want 404, got %d", st)
	}

	// Expiry.
	_, token2 := e.invite("Kim", "")
	e.clock.Advance(24*time.Hour - time.Second)
	if !e.inviteInfo(token2).Valid {
		t.Error("an invitation lives for a full 24 hours")
	}
	e.clock.Advance(2 * time.Second)
	if e.inviteInfo(token2).Valid {
		t.Error("an invitation must expire after 24 hours")
	}
	if st, _ := acc(e.newClient(), token2, map[string]string{"name": "Kim", "email": "kim@example.com", "password": testPassword}); st != http.StatusNotFound {
		t.Errorf("expired token: want 404, got %d", st)
	}

	// Validation of the request that creates one.
	e.confirm(e.http)
	for name, body := range map[string]map[string]string{
		"no name":   {"email": "x@example.com"},
		"bad email": {"name": "X", "email": "nope"},
	} {
		if st := e.call("POST", "/api/invites", body, nil); st != http.StatusBadRequest {
			t.Errorf("create invite, %s: want 400, got %d", name, st)
		}
	}
}

func TestInviteWithoutPasswordNeedsAPasskey(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.setup()
	_, token := e.invite("Sam", "")
	sam := e.newClient()
	var out map[string]any
	if st := e.callWith(sam, "POST", "/api/invites/"+token+"/accept", map[string]string{"name": "Sam", "email": "sam@example.com"}, &out, nil); st != http.StatusOK || out["passwordLogin"] != false {
		t.Fatalf("accept without password: %d %v", st, out)
	}
	// The session works for registering a passkey, and nothing else signs Sam in.
	if st := e.passwordLogin(e.newClient(), "sam@example.com", ""); st != http.StatusUnauthorized {
		t.Errorf("password sign-in for a passwordless account: want 401, got %d", st)
	}
	var parents []ParentView
	e.mustCall("GET", "/api/users", nil, &parents)
	var listed *ParentView
	for i := range parents {
		if parents[i].Email == "sam@example.com" {
			listed = &parents[i]
		}
	}
	if listed == nil || listed.Passkeys != 0 || listed.PasswordLogin {
		t.Fatalf("pending parent as listed: %+v", listed)
	}

	a := newSoftAuthenticator(t, origin)
	if st, _ := e.registerPasskey(sam, a, "Sam's phone"); st != http.StatusOK {
		t.Fatalf("register: %d", st)
	}
	if st := e.passkeyLogin(e.newClient(), a); st != http.StatusOK {
		t.Errorf("passkey sign-in: %d", st)
	}
	// The only passkey cannot go while password sign-in is off.
	var list []PasskeyView
	e.callWith(sam, "GET", "/api/passkeys", nil, &list, nil)
	if st := e.callWith(sam, "DELETE", "/api/passkeys/"+list[0].ID, nil, nil, nil); st != http.StatusConflict {
		t.Errorf("removing the only passkey: want 409, got %d", st)
	}
}

func TestResetLogin(t *testing.T) {
	e, origin := passkeyEnv(t)
	me := e.setup()
	sam := e.addParent("Sam", "sam@example.com")
	a := newSoftAuthenticator(t, origin)
	e.registerPasskey(sam, a, "Old phone")
	var parents []ParentView
	e.mustCall("GET", "/api/users", nil, &parents)
	var samID string
	for _, p := range parents {
		if p.Email == "sam@example.com" {
			samID = p.ID
		}
	}

	if st := e.call("POST", "/api/users/"+me.ID+"/reset-login", nil, nil); st != http.StatusBadRequest {
		t.Errorf("resetting yourself: want 400, got %d", st)
	}
	if st := e.call("POST", "/api/users/nope/reset-login", nil, nil); st != http.StatusNotFound {
		t.Errorf("unknown parent: want 404, got %d", st)
	}
	var first, second inviteReply
	e.mustCall("POST", "/api/users/"+samID+"/reset-login", nil, &first)
	e.mustCall("POST", "/api/users/"+samID+"/reset-login", nil, &second)
	tok := func(r inviteReply) string { u, _ := url.Parse(r.URL); return u.Query().Get("token") }
	if v := e.inviteInfo(tok(second)); !v.Valid || !v.Reset || v.Name != "Sam" {
		t.Fatalf("reset info: %+v", v)
	}
	if e.inviteInfo(tok(first)).Valid {
		t.Error("a new reset link must replace the earlier one")
	}

	// Accepting sets a new password and signs out everything else, including passkeys.
	newSam := e.newClient()
	var out map[string]any
	if st := e.callWith(newSam, "POST", "/api/invites/"+tok(second)+"/accept", map[string]string{"password": "a brand new secret"}, &out, nil); st != http.StatusOK {
		t.Fatalf("accept reset: %d", st)
	}
	if u, n, pw := e.sessionOf(newSam); u == nil || u.ID != samID || n != 0 || !pw {
		t.Fatalf("after reset: %v %d %v", u, n, pw)
	}
	if u, _, _ := e.sessionOf(sam); u != nil {
		t.Error("the old session must be signed out")
	}
	if st := e.passkeyLogin(e.newClient(), a); st != http.StatusUnauthorized {
		t.Errorf("the old passkey must be gone: got %d", st)
	}
	if st := e.passwordLogin(e.newClient(), "sam@example.com", testPassword); st != http.StatusUnauthorized {
		t.Errorf("the old password must be gone: got %d", st)
	}
	if st := e.passwordLogin(e.newClient(), "sam@example.com", "a brand new secret"); st != http.StatusOK {
		t.Errorf("the new password: %d", st)
	}
}

func TestLastParentProtection(t *testing.T) {
	e, _ := passkeyEnv(t)
	me := e.setup()
	if st := e.call("DELETE", "/api/users/"+me.ID, nil, nil); st != http.StatusBadRequest {
		t.Errorf("deleting yourself: want 400, got %d", st)
	}

	// Sam joined without a password and has no passkey yet: nobody can sign in as Sam.
	_, token := e.invite("Sam", "")
	sam := e.newClient()
	e.callWith(sam, "POST", "/api/invites/"+token+"/accept", map[string]string{"name": "Sam", "email": "sam@example.com"}, nil, nil)
	var parents []ParentView
	e.mustCall("GET", "/api/users", nil, &parents)
	var samID string
	for _, p := range parents {
		if p.Email == "sam@example.com" {
			samID = p.ID
		}
	}
	// Sam may not remove Alex: that would leave only an account with no way back in.
	if st := e.callWith(sam, "DELETE", "/api/users/"+me.ID, nil, nil, nil); st != http.StatusConflict {
		t.Errorf("removing the only parent who can sign in: want 409, got %d", st)
	}
	var still []User
	e.mustCall("GET", "/api/users", nil, &still)
	if len(still) != 2 {
		t.Fatalf("%d parents remain", len(still))
	}
	// Alex may remove Sam.
	if st := e.call("DELETE", "/api/users/"+samID, nil, nil); st != http.StatusOK {
		t.Errorf("removing a pending parent: %d", st)
	}
	if st := e.call("DELETE", "/api/users/"+samID, nil, nil); st != http.StatusNotFound {
		t.Errorf("removing again: want 404, got %d", st)
	}
}

func TestOpenInvitesAreBounded(t *testing.T) {
	e, _ := passkeyEnv(t)
	e.setup()
	for i := range maxLiveInvites {
		if st := e.call("POST", "/api/invites", map[string]string{"name": "P"}, nil); st != http.StatusOK {
			t.Fatalf("invite %d: %d", i, st)
		}
	}
	if st := e.call("POST", "/api/invites", map[string]string{"name": "P"}, nil); st != http.StatusConflict {
		t.Errorf("past the limit: want 409, got %d", st)
	}
	e.clock.Advance(inviteTTL + time.Second)
	e.confirm(e.http)
	if st := e.call("POST", "/api/invites", map[string]string{"name": "P"}, nil); st != http.StatusOK {
		t.Errorf("after they expired: %d", st)
	}
}

func TestInviteTokenThrottle(t *testing.T) {
	e, _ := passkeyEnv(t)
	e.setup()
	c := e.newClient()
	for range 20 {
		e.callWith(c, "GET", "/api/invites/guess", nil, nil, nil)
	}
	if st := e.callWith(c, "GET", "/api/invites/guess", nil, nil, nil); st != http.StatusTooManyRequests {
		t.Errorf("after 20 wrong tokens: want 429, got %d", st)
	}
	_, token := e.invite("Sam", "")
	if st := e.callWith(c, "POST", "/api/invites/"+token+"/accept", map[string]string{"name": "Sam", "email": "sam@example.com"}, nil, nil); st != http.StatusTooManyRequests {
		t.Errorf("accept while locked: want 429, got %d", st)
	}
}

// ---------------------------------------------------------------- audit

func TestAuditLog(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.setup()
	e.passwordLogin(e.newClient(), "alex@example.com", testPassword)
	a := newSoftAuthenticator(t, origin)
	_, pk := e.registerPasskey(e.http, a, "Phone")
	e.passkeyLogin(e.newClient(), a)
	e.mustCall("DELETE", "/api/passkeys/"+pk.ID, nil, nil)
	_, token := e.invite("Sam", "")
	e.callWith(e.newClient(), "POST", "/api/invites/"+token+"/accept", map[string]string{"name": "Sam", "email": "sam@example.com", "password": testPassword}, nil, nil)

	var rows []AuditRow
	e.mustCall("GET", "/api/audit", nil, &rows)
	var kinds []string
	for _, r := range rows {
		kinds = append(kinds, r.Kind+":"+r.Detail)
		if r.TS == 0 || r.Actor == "" {
			t.Errorf("incomplete row %+v", r)
		}
	}
	want := []string{"invite_used:new parent", "invite_created:Sam", "passkey_removed:Phone", "login:passkey", "passkey_added:Phone", "login:password"}
	if strings.Join(kinds, ",") != strings.Join(want, ",") {
		t.Fatalf("audit = %v\nwant    %v", kinds, want)
	}
	if rows[0].Actor != "Sam" || rows[1].Actor != "Alex" {
		t.Errorf("actors: %q %q", rows[0].Actor, rows[1].Actor)
	}
	var some []AuditRow
	e.mustCall("GET", "/api/audit?limit=2", nil, &some)
	if len(some) != 2 {
		t.Errorf("limit=2 returned %d rows", len(some))
	}
	for _, q := range []string{"0", "201", "x"} {
		if st := e.call("GET", "/api/audit?limit="+q, nil, nil); st != http.StatusBadRequest {
			t.Errorf("limit=%s: want 400, got %d", q, st)
		}
	}
	// Nothing secret is written.
	raw, _ := json.Marshal(rows)
	for _, secret := range []string{token, testPassword, b64(a.credID)} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("the audit log contains a secret")
		}
	}
	e.clock.Advance(181 * 24 * time.Hour)
	e.srv.maintain(t.Context())
	left, err := e.srv.store.Audit(t.Context(), 10)
	if err != nil || len(left) != 0 {
		t.Errorf("old audit rows must be purged: %v %v", left, err)
	}
}
