package oidc

import (
	"crypto/subtle"
	"errors"
	"log/slog"
	"mindflow/internal/account"
	"mindflow/internal/account/authentication"
	"mindflow/internal/account/session"
	"net/http"
)

// HTTP is the request boundary needed by this domain's routes.
type HTTP interface {
	Endpoint(pattern string, authenticated bool, administrator bool, handler func(http.ResponseWriter, *http.Request) (any, error))
	Decode(writer http.ResponseWriter, request *http.Request, value any) error
	Limited(request *http.Request, key string) bool
	CurrentUser(request *http.Request) account.User
}
type httpHandler struct {
	service *Service
	routes  HTTP
}

// redirected tells the HTTP boundary that the response has been written.
type redirected struct{}

// ResponseWritten marks the response as complete.
func (redirected) ResponseWritten() {}

const stateCookie = "mindflow_oidc"

// RegisterHTTP registers routes owned by this domain.
func (a *Service) RegisterHTTP(routes HTTP) {
	handler := &httpHandler{service: a, routes: routes}
	routes.Endpoint("GET /api/v1/auth/methods", false, false, handler.methods)
	routes.Endpoint("GET /api/v1/auth/oidc/login", false, false, handler.login)
	routes.Endpoint("GET /api/v1/auth/oidc/callback", false, false, handler.callback)
	routes.Endpoint("GET /api/v1/auth/oidc/link", true, false, handler.status)
	routes.Endpoint("POST /api/v1/auth/oidc/link", true, false, handler.link)
	routes.Endpoint("DELETE /api/v1/auth/oidc/link", true, false, handler.unlink)
	routes.Endpoint("GET /api/v1/admin/oidc", true, true, handler.getSettings)
	routes.Endpoint("PUT /api/v1/admin/oidc", true, true, handler.saveSettings)
}

func (a *httpHandler) methods(_ http.ResponseWriter, request *http.Request) (any, error) {
	return a.service.Methods(request.Context())
}

func (a *httpHandler) getSettings(_ http.ResponseWriter, request *http.Request) (any, error) {
	return a.service.Settings(request.Context())
}

func (a *httpHandler) saveSettings(writer http.ResponseWriter, request *http.Request) (any, error) {
	var config Config
	err := a.routes.Decode(writer, request, &config)
	if err != nil {
		return nil, err
	}

	return map[string]bool{"ok": true}, a.service.Save(request.Context(), config)
}

// login is a top-level browser navigation, so failures redirect back to the application.
func (a *httpHandler) login(writer http.ResponseWriter, request *http.Request) (any, error) {
	if a.routes.Limited(request, "oidc") {
		return a.fail(writer, request, failure("rate_limit", "Please retry in a minute."))
	}
	target, state, err := a.service.start(request.Context(), "")
	if err != nil {
		return a.fail(writer, request, err)
	}
	a.setState(writer, state, int(flowLifetime.Seconds()))
	http.Redirect(writer, request, target, http.StatusSeeOther)

	return redirected{}, nil
}

func (a *httpHandler) link(writer http.ResponseWriter, request *http.Request) (any, error) {
	target, state, err := a.service.start(request.Context(), authentication.Current(request.Context()).SessionID)
	if err != nil {
		return nil, err
	}
	a.setState(writer, state, int(flowLifetime.Seconds()))

	return map[string]string{"url": target}, nil
}

func (a *httpHandler) status(_ http.ResponseWriter, request *http.Request) (any, error) {
	config, _, err := a.service.configuration.OIDC(request.Context())
	if err != nil {
		return nil, err
	}
	link, err := a.service.accounts.ExternalLink(request.Context(), a.routes.CurrentUser(request).ID, config.Issuer)

	return map[string]any{
		"enabled": config.Enabled, "buttonLabel": config.ButtonLabel, "linked": link.Linked,
		"canUnlink": link.Linked && link.HasPassword && config.PasswordLoginEnabled(),
	}, err
}

func (a *httpHandler) unlink(_ http.ResponseWriter, request *http.Request) (any, error) {
	config, _, err := a.service.configuration.OIDC(request.Context())
	if err != nil {
		return nil, err
	}
	if !config.PasswordLoginEnabled() {
		return nil, invalid("Unlinking is unavailable while password sign-in is disabled.")
	}

	return map[string]bool{"ok": true}, a.service.accounts.UnlinkExternal(request.Context(), a.routes.CurrentUser(request).ID)
}

func (a *httpHandler) callback(writer http.ResponseWriter, request *http.Request) (any, error) {
	if a.routes.Limited(request, "oidc-callback") {
		return a.fail(writer, request, failure("rate_limit", "Please retry in a minute."))
	}
	state := request.URL.Query().Get("state")
	cookie, err := request.Cookie(stateCookie)
	// The cookie proves this browser started the request, preventing login CSRF.
	if err != nil || state == "" || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(state)) != 1 {
		return a.fail(writer, request, failure("expired", "This sign-in expired."))
	}
	a.setState(writer, "", -1)
	pending, found := a.service.flows.take(state)
	if !found {
		return a.fail(writer, request, failure("expired", "This sign-in expired."))
	}
	code := request.URL.Query().Get("code")
	if code == "" {
		return a.fail(writer, request, failure("denied", "The provider did not authorize the sign-in."))
	}
	var actor session.Principal
	if pending.sessionID != "" {
		actor, err = a.currentSession(request)
		if err != nil || actor.SessionID != pending.sessionID {
			return a.fail(writer, request, failure("expired", "Sign in again before linking."))
		}
	}
	identity, err := a.service.complete(request.Context(), pending, code)
	if err != nil {
		return a.fail(writer, request, err)
	}
	if pending.sessionID != "" {
		err = a.service.accounts.LinkExternal(request.Context(), actor.ID, identity)
		if err != nil {
			return a.fail(writer, request, err)
		}

		return a.redirect(writer, request, "#oidc-linked")
	}
	credential, err := a.service.signIn(request.Context(), identity)
	if err != nil {
		return a.fail(writer, request, err)
	}
	a.service.authentication.SetSessionCookie(writer, credential.Cookie)

	return a.redirect(writer, request, "#oidc-signed-in")
}

func (a *httpHandler) currentSession(request *http.Request) (session.Principal, error) {
	cookie, err := request.Cookie("mindflow_session")
	if err != nil {
		return session.Principal{}, wrap("read session", err)
	}

	return a.service.authentication.Authenticate(request.Context(), cookie.Value)
}

// fail logs provider problems and passes only a stable code to the browser.
func (a *httpHandler) fail(writer http.ResponseWriter, request *http.Request, err error) (any, error) {
	code := "provider"
	if domain, ok := errors.AsType[interface {
		error
		FailureCode() string
	}](err); ok {
		code = domain.FailureCode()
	}
	slog.Warn("OpenID Connect sign-in failed", "code", code, "request", request.Header.Get("X-Request-ID"), "error", err)

	return a.redirect(writer, request, "#oidc-error/"+code)
}

func (a *httpHandler) redirect(writer http.ResponseWriter, request *http.Request, fragment string) (any, error) {
	_, publicURL, err := a.service.configuration.OIDC(request.Context())
	if err != nil {
		return nil, err
	}
	// The target is the configured public URL; only the fragment varies and never reaches a server.
	http.Redirect(writer, request, publicURL+"/"+fragment, http.StatusSeeOther) //nolint:gosec // G710: not influenced by the request's destination.

	return redirected{}, nil
}

//nolint:gosec // G124: secure attributes are always set; explicit local development alone permits HTTP.
func (a *httpHandler) setState(writer http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(writer, &http.Cookie{Name: stateCookie, Value: value, Path: "/api/v1/auth/oidc", MaxAge: maxAge, HttpOnly: true, Secure: !a.service.dev, SameSite: http.SameSiteLaxMode})
}
