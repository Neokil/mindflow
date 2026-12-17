package mindflow_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"mindflow/internal/mindflow"
	"mindflow/internal/mindflow/storage"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const (
	ownerAddress      = "owner@example.com"
	administratorRole = "admin"
	bootstrapSecret   = "operator-secret"
	issuerKey         = "issuer"
	secretKey         = "clientSecret"
)

// fakeProvider is a minimal OpenID provider that signs real tokens and enforces PKCE.
type fakeProvider struct {
	server *httptest.Server
	signer jose.Signer
	mutex  sync.Mutex
	// claims describe the person who approves the next authorization.
	claims    map[string]any
	nonce     string
	challenge string
}

func newProvider(t *testing.T) *fakeProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "test"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	provider := &fakeProvider{signer: signer}
	reply := func(writer http.ResponseWriter, value any) {
		writer.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(writer).Encode(value)
		if err != nil {
			t.Error(err)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(writer http.ResponseWriter, _ *http.Request) {
		base := provider.server.URL
		reply(writer, map[string]any{issuerKey: base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token", "userinfo_endpoint": base + "/userinfo", "jwks_uri": base + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("/keys", func(writer http.ResponseWriter, _ *http.Request) {
		reply(writer, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "test", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/token", func(writer http.ResponseWriter, request *http.Request) {
		provider.mutex.Lock()
		defer provider.mutex.Unlock()
		sum := sha256.Sum256([]byte(request.FormValue("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != provider.challenge {
			writer.WriteHeader(http.StatusBadRequest)

			return
		}
		// Like Authelia, the ID token carries no profile claims.
		payload, _ := json.Marshal(map[string]any{"iss": provider.server.URL, "aud": "mindflow", "sub": provider.claims["sub"], "nonce": provider.nonce, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix()})
		signed, _ := provider.signer.Sign(payload)
		token, _ := signed.CompactSerialize()
		reply(writer, map[string]any{"access_token": "access", "token_type": "Bearer", "id_token": token})
	})
	mux.HandleFunc("/userinfo", func(writer http.ResponseWriter, _ *http.Request) {
		provider.mutex.Lock()
		defer provider.mutex.Unlock()
		reply(writer, provider.claims)
	})
	provider.server = httptest.NewServer(mux)
	t.Cleanup(provider.server.Close)

	return provider
}

func person(subject, email string, groups ...string) map[string]any {
	return map[string]any{"sub": subject, emailField: email, "email_verified": true, nameField: "Person " + subject, "groups": groups}
}

func (p *fakeProvider) config(changes map[string]any) map[string]any {
	config := map[string]any{"enabled": true, "disablePasswordLogin": false, issuerKey: p.server.URL, "clientId": "mindflow", secretKey: "provider-secret", "buttonLabel": "", "adminGroup": "", "groupsClaim": ""}
	maps.Copy(config, changes)

	return config
}

// authorize approves a pending request as the given person and returns the callback path.
func (p *fakeProvider) authorize(t *testing.T, target string, claims map[string]any) string {
	t.Helper()
	parsed, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	p.mutex.Lock()
	p.claims, p.nonce, p.challenge = claims, query.Get("nonce"), query.Get("code_challenge")
	p.mutex.Unlock()

	return "/api/v1/auth/oidc/callback?code=code&state=" + url.QueryEscape(query.Get("state"))
}

func (c *testClient) navigate(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	c.t.Helper()
	request := httptest.NewRequestWithContext(c.t.Context(), http.MethodGet, path, nil)
	for _, cookie := range cookies {
		request.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	c.a.ServeHTTP(w, request)

	return w
}

// externalLogin runs a complete sign-in in a fresh browser and returns it with the final redirect.
func externalLogin(owner *testClient, provider *fakeProvider, claims map[string]any) (*testClient, string) {
	t := owner.t
	t.Helper()
	browser := &testClient{a: owner.a, db: owner.db, t: t}
	start := browser.navigate("/api/v1/auth/oidc/login")
	if start.Code != http.StatusSeeOther || len(start.Result().Cookies()) == 0 {
		t.Fatalf("start: %d %s", start.Code, start.Header().Get("Location"))
	}
	callback := provider.authorize(t, start.Header().Get("Location"), claims)
	finish := browser.navigate(callback, start.Result().Cookies()[0])
	for _, cookie := range finish.Result().Cookies() {
		if cookie.Name == "mindflow_session" {
			browser.cookie = cookie
			var current struct {
				CSRF string `json:"csrf"`
			}
			err := json.Unmarshal(browser.ok("GET", "/api/v1/auth/me", nil).Body.Bytes(), &current)
			if err != nil {
				t.Fatal(err)
			}
			browser.csrf = current.CSRF
		}
	}

	return browser, strings.TrimPrefix(finish.Header().Get("Location"), "http://localhost:5173/")
}

func (c *testClient) text(query string) string {
	c.t.Helper()
	var value string
	err := c.db.QueryRowContext(c.t.Context(), query).Scan(&value)
	if err != nil {
		c.t.Fatal(err)
	}

	return value
}

func oidcFixture(t *testing.T, changes map[string]any) (*testClient, *fakeProvider) {
	t.Helper()
	owner := fixture(t)
	owner.setup()
	provider := newProvider(t)
	owner.ok("PUT", "/api/v1/admin/oidc", provider.config(changes))

	return owner, provider
}

func TestOIDCSettingsKeepSecretsAndSurviveOtherSettings(t *testing.T) {
	t.Parallel()
	owner, provider := oidcFixture(t, nil)
	body := owner.ok("GET", "/api/v1/admin/oidc", nil).Body.String()
	if strings.Contains(body, "provider-secret") || !strings.Contains(body, `"secretConfigured":true`) || !strings.Contains(body, "/api/v1/auth/oidc/callback") {
		t.Fatal(body)
	}
	// A blank secret keeps the stored one, but never moves it to another issuer.
	owner.ok("PUT", "/api/v1/admin/oidc", provider.config(map[string]any{secretKey: ""}))
	other := newProvider(t)
	if owner.request("PUT", "/api/v1/admin/oidc", other.config(map[string]any{secretKey: ""})).Code != http.StatusBadRequest {
		t.Fatal("secret was reused for a different issuer")
	}
	if owner.request("PUT", "/api/v1/admin/oidc", provider.config(map[string]any{issuerKey: provider.server.URL + "/wrong"})).Code != http.StatusBadRequest {
		t.Fatal("unreachable provider accepted")
	}
	settings := setupBody()["settings"]
	owner.ok("PUT", "/api/v1/admin/settings", settings)
	if !strings.Contains(owner.ok("GET", "/api/v1/auth/methods", nil).Body.String(), `"oidc":true`) {
		t.Fatal("server settings erased the provider")
	}
	if strings.Contains(owner.ok("GET", "/api/v1/admin/settings", nil).Body.String(), "provider-secret") {
		t.Fatal("provider secret leaked")
	}
}

func TestOIDCCreatesLinksAndRejectsAccounts(t *testing.T) {
	t.Parallel()
	owner, provider := oidcFixture(t, nil)

	_, target := externalLogin(owner, provider, person("new", "new@example.com"))
	if target != "#oidc-signed-in" || owner.text("SELECT role||':'||status||':'||display_name FROM users WHERE email='new@example.com'") != "user:active:Person new" {
		t.Fatal("account not created", target)
	}
	// The same subject keeps its account even when the email changes.
	externalLogin(owner, provider, person("new", "renamed@example.com"))
	if owner.text("SELECT count(*) FROM users") != "2" {
		t.Fatal("duplicate account")
	}
	// A verified email adopts the existing account.
	adopted, _ := externalLogin(owner, provider, person("boss", ownerAddress))
	if adopted.cookie == nil || owner.text("SELECT count(*) FROM users") != "2" {
		t.Fatal("existing account not linked")
	}
	_, target = externalLogin(owner, provider, person("intruder", ownerAddress))
	if target != "#oidc-error/identity_conflict" {
		t.Fatal(target)
	}
	unverified := person("stranger", "stranger@example.com")
	unverified["email_verified"] = false
	_, target = externalLogin(owner, provider, unverified)
	if target != "#oidc-error/email_unverified" || owner.text("SELECT count(*) FROM users") != "2" {
		t.Fatal("unverified email accepted", target)
	}
	// Invitations are activated by the matching identity.
	owner.ok("POST", "/api/v1/admin/users", map[string]string{emailField: "invited@example.com", roleField: userRole})
	externalLogin(owner, provider, person("invited", "invited@example.com"))
	if owner.text("SELECT status FROM users WHERE email='invited@example.com'") != "active" {
		t.Fatal("invitation not activated")
	}
	_, err := owner.db.ExecContext(t.Context(), "UPDATE users SET status='inactive' WHERE email='invited@example.com'")
	if err != nil {
		t.Fatal(err)
	}
	blocked, target := externalLogin(owner, provider, person("invited", "invited@example.com"))
	if blocked.cookie != nil || target != "#oidc-error/account_unavailable" {
		t.Fatal("deactivated account signed in", target)
	}
}

func TestOIDCStateIsBoundToTheBrowserAndSingleUse(t *testing.T) {
	t.Parallel()
	owner, provider := oidcFixture(t, nil)
	start := owner.navigate("/api/v1/auth/oidc/login")
	callback := provider.authorize(t, start.Header().Get("Location"), person("a", "a@example.com"))
	foreign := owner.navigate(callback)
	if !strings.HasSuffix(foreign.Header().Get("Location"), "#oidc-error/expired") {
		t.Fatal("callback without state cookie accepted", foreign.Header().Get("Location"))
	}
	owner.navigate(callback, start.Result().Cookies()[0])
	replay := owner.navigate(callback, start.Result().Cookies()[0])
	if !strings.HasSuffix(replay.Header().Get("Location"), "#oidc-error/expired") {
		t.Fatal("state replayed", replay.Header().Get("Location"))
	}
}

func TestOIDCAdminGroupControlsRolesButKeepsAnAdministrator(t *testing.T) {
	t.Parallel()
	owner, provider := oidcFixture(t, map[string]any{"adminGroup": "admins"})
	// The only administrator cannot be demoted by the provider.
	externalLogin(owner, provider, person("boss", ownerAddress))
	if owner.text("SELECT role FROM users WHERE email='owner@example.com'") != administratorRole {
		t.Fatal("last administrator demoted")
	}
	externalLogin(owner, provider, person("second", "second@example.com", "staff", "admins"))
	if owner.text("SELECT role FROM users WHERE email='second@example.com'") != administratorRole {
		t.Fatal("group member is not an administrator")
	}
	externalLogin(owner, provider, person("second", "second@example.com"))
	if owner.text("SELECT role FROM users WHERE email='second@example.com'") != "user" {
		t.Fatal("removed member kept the role")
	}
}

func TestDisabledPasswordLoginAndOperatorRecovery(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "recovery.sqlite")
	data, err := storage.OpenData(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = data.Close() })
	application, err := mindflow.New(t.Context(), data, mindflow.Config{Dev: true, Bootstrap: bootstrapSecret})
	if err != nil {
		t.Fatal(err)
	}
	owner := &testClient{a: application, t: t}
	owner.setup()
	provider := newProvider(t)
	owner.ok("PUT", "/api/v1/admin/oidc", provider.config(map[string]any{"disablePasswordLogin": true}))

	anonymous := &testClient{a: application, t: t}
	credentials := map[string]string{emailField: ownerAddress, passwordField: "a long owner password"} //nolint:gosec // G101: disposable test credentials.
	for _, response := range []*httptest.ResponseRecorder{
		anonymous.request("POST", "/api/v1/auth/login", credentials),
		anonymous.request("POST", "/api/v1/auth/forgot-password", map[string]string{emailField: ownerAddress}),
		owner.request("POST", "/api/v1/admin/users", map[string]string{emailField: "x@example.com", roleField: userRole}),
	} {
		if response.Code != http.StatusForbidden {
			t.Fatal("password flow allowed", response.Code, response.Body.String())
		}
	}

	_, err = mindflow.AdminLoginLink(t.Context(), data, "nobody@example.com")
	if err == nil {
		t.Fatal("link issued for unknown account")
	}
	link, err := mindflow.AdminLoginLink(t.Context(), data, ownerAddress)
	if err != nil {
		t.Fatal(err)
	}
	_, token, found := strings.Cut(link, "/#admin-login/")
	if !found {
		t.Fatal(link)
	}
	signedIn := anonymous.ok("POST", "/api/v1/auth/admin-login", map[string]string{"token": token})
	if len(signedIn.Result().Cookies()) != 1 {
		t.Fatal("no session")
	}
	if anonymous.request("POST", "/api/v1/auth/admin-login", map[string]string{"token": token}).Code != http.StatusUnauthorized {
		t.Fatal("link reused")
	}

	err = mindflow.EnablePasswordLogin(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}
	anonymous.ok("POST", "/api/v1/auth/login", credentials)
}

func TestProfileLinkAndUnlink(t *testing.T) {
	t.Parallel()
	owner, provider := oidcFixture(t, nil)
	start := owner.ok("POST", "/api/v1/auth/oidc/link", map[string]any{})
	var link struct {
		URL string `json:"url"`
	}
	err := json.Unmarshal(start.Body.Bytes(), &link)
	if err != nil {
		t.Fatal(err)
	}
	// Linking works for a provider address that differs from the account's.
	callback := provider.authorize(t, link.URL, person("work", "work@corp.example"))
	finish := owner.navigate(callback, start.Result().Cookies()[0], owner.cookie)
	if !strings.HasSuffix(finish.Header().Get("Location"), "#oidc-linked") {
		t.Fatal(finish.Header().Get("Location"))
	}
	if !strings.Contains(owner.ok("GET", "/api/v1/auth/oidc/link", nil).Body.String(), `"linked":true`) {
		t.Fatal("not linked")
	}
	linked, _ := externalLogin(owner, provider, person("work", "work@corp.example"))
	if !strings.Contains(linked.ok("GET", "/api/v1/auth/me", nil).Body.String(), ownerAddress) {
		t.Fatal("linked identity opened another account")
	}
	owner.ok("DELETE", "/api/v1/auth/oidc/link", nil)
	// Accounts without a password cannot strand themselves.
	created, _ := externalLogin(owner, provider, person("only", "only@example.com"))
	if created.request("DELETE", "/api/v1/auth/oidc/link", nil).Code != http.StatusBadRequest {
		t.Fatal("passwordless account unlinked")
	}
}
