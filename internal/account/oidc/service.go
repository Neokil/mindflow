package oidc

import (
	"context"
	"crypto/rand"
	"mindflow/internal/account"
	"mindflow/internal/account/authentication"
	"mindflow/internal/account/session"
	"mindflow/internal/account/storage"

	"golang.org/x/oauth2"
)

// callbackPath is registered as the redirect URI at the provider.
const callbackPath = "/api/v1/auth/oidc/callback"

// Configuration stores the provider settings alongside the public URL.
type Configuration interface {
	OIDC(ctx context.Context) (Config, string, error)
	SaveOIDC(ctx context.Context, config Config) error
}

// Welcome queues the onboarding message for new accounts.
type Welcome interface {
	QueueWelcomeWithin(ctx context.Context, transaction *storage.Transaction, user account.User, publicURL string) error
}

// Service runs the authorization code flow with PKCE.
type Service struct {
	accounts       *account.Service
	authentication *authentication.Service
	configuration  Configuration
	welcome        Welcome
	flows          flows
	dev            bool
}

// NewService supplies account, session and settings collaborators.
func NewService(accounts *account.Service, sessions *authentication.Service, configuration Configuration, welcome Welcome, dev bool) *Service {
	return &Service{accounts: accounts, authentication: sessions, configuration: configuration, welcome: welcome, dev: dev, flows: flows{pending: map[string]flow{}}}
}

// Settings is the administrator view of the configuration, without the secret.
type Settings struct {
	Config           Config `json:"config"`
	SecretConfigured bool   `json:"secretConfigured"`
	RedirectURI      string `json:"redirectUri"`
}

// Methods tells the sign-in screen what to offer.
type Methods struct {
	Password    bool   `json:"password"`
	OIDC        bool   `json:"oidc"`
	ButtonLabel string `json:"buttonLabel"`
}

// Methods returns the available sign-in methods.
func (a *Service) Methods(ctx context.Context) (Methods, error) {
	config, _, err := a.configuration.OIDC(ctx)
	if err != nil {
		// Before setup there are no settings, only passwords.
		return Methods{Password: true}, nil //nolint:nilerr // The uninitialized application is not a failure.
	}

	return Methods{Password: config.PasswordLoginEnabled(), OIDC: config.Enabled, ButtonLabel: config.ButtonLabel}, nil
}

// Settings returns the configuration for administrators.
func (a *Service) Settings(ctx context.Context) (Settings, error) {
	config, publicURL, err := a.configuration.OIDC(ctx)
	if err != nil {
		return Settings{}, err
	}
	config = config.normalize()
	configured := config.ClientSecret != ""
	config.ClientSecret = ""

	return Settings{Config: config, SecretConfigured: configured, RedirectURI: publicURL + callbackPath}, nil
}

// Save validates the configuration, contacting the provider before enabling it.
func (a *Service) Save(ctx context.Context, config Config) error {
	old, _, err := a.configuration.OIDC(ctx)
	if err != nil {
		return err
	}
	config = config.normalize()
	// A stored secret is never sent to a different issuer.
	if config.ClientSecret == "" && config.Issuer == old.Issuer {
		config.ClientSecret = old.ClientSecret
	}
	if config.Enabled {
		err = config.validate(a.dev)
		if err != nil {
			return err
		}
		_, err = discover(ctx, config.Issuer)
		if err != nil {
			return invalid("The provider could not be reached. Check the issuer URL, including any trailing slash.")
		}
	}

	return a.configuration.SaveOIDC(ctx, config)
}

// start creates a pending request and returns the provider URL and its state.
func (a *Service) start(ctx context.Context, sessionID string) (string, string, error) {
	config, publicURL, err := a.enabled(ctx)
	if err != nil {
		return "", "", err
	}
	provider, err := discover(ctx, config.Issuer)
	if err != nil {
		return "", "", failure("provider", "The identity provider is unreachable.")
	}
	state := rand.Text()
	pending := flow{nonce: rand.Text(), verifier: oauth2.GenerateVerifier(), issuer: config.Issuer, sessionID: sessionID}
	err = a.flows.add(state, pending)
	if err != nil {
		return "", "", err
	}
	target := client(provider, config, publicURL+callbackPath).AuthCodeURL(state, oauth2.SetAuthURLParam("nonce", pending.nonce), oauth2.S256ChallengeOption(pending.verifier))

	return target, state, nil
}

// complete exchanges the code of a pending request for a verified identity.
func (a *Service) complete(ctx context.Context, pending flow, code string) (account.ExternalIdentity, error) {
	config, publicURL, err := a.enabled(ctx)
	if err != nil {
		return account.ExternalIdentity{}, err
	}
	if config.Issuer != pending.issuer {
		return account.ExternalIdentity{}, failure("provider", "The provider settings changed. Please retry.")
	}

	return exchange(ctx, config, publicURL+callbackPath, code, pending)
}

func (a *Service) signIn(ctx context.Context, identity account.ExternalIdentity) (session.Credential, error) {
	_, publicURL, err := a.enabled(ctx)
	if err != nil {
		return session.Credential{}, err
	}
	user, err := a.accounts.SignInExternal(ctx, identity, func(ctx context.Context, transaction *storage.Transaction, user account.User) error {
		return a.welcome.QueueWelcomeWithin(ctx, transaction, user, publicURL)
	})
	if err != nil {
		return session.Credential{}, err
	}

	return a.authentication.StartSession(ctx, user.ID)
}

func (a *Service) enabled(ctx context.Context) (Config, string, error) {
	config, publicURL, err := a.configuration.OIDC(ctx)
	if err == nil && !config.Enabled {
		err = failure("oidc_disabled", "OpenID Connect sign-in is disabled.")
	}

	return config.normalize(), publicURL, err
}
