package authentication

import (
	"context"
	"errors"
	"mindflow/internal/account"
	"mindflow/internal/account/session"
)

// LoginCommand contains the credentials supplied at sign-in.
type LoginCommand struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// LoginResult returns public sign-in data while hiding the session cookie.
type LoginResult struct {
	User   account.User `json:"user"`
	CSRF   string       `json:"csrf"`
	Cookie string       `json:"-"`
}

// Policy reports which login methods the operator allows.
type Policy interface {
	PasswordLoginEnabled(ctx context.Context) (bool, error)
}

// Service authenticates requests using account and session collaborators.
type Service struct {
	accounts *account.Service
	sessions *session.Service
	policy   Policy
	dev      bool
}

// NewService constructs authentication without its own storage.
func NewService(accounts *account.Service, sessions *session.Service, policy Policy, dev bool) *Service {
	return &Service{accounts: accounts, sessions: sessions, policy: policy, dev: dev}
}

// Login verifies account credentials before creating a separate session.
func (a *Service) Login(ctx context.Context, command LoginCommand) (LoginResult, error) {
	enabled, err := a.policy.PasswordLoginEnabled(ctx)
	if err != nil {
		return LoginResult{}, err
	}
	if !enabled {
		return LoginResult{}, failure("password_disabled", "Password sign-in is disabled.")
	}
	user, err := a.accounts.VerifyCredentials(ctx, command.Email, command.Password)
	if err != nil {
		return LoginResult{}, err
	}
	err = a.accounts.RecordActivity(ctx, user.ID)
	if err != nil {
		return LoginResult{}, err
	}

	return a.startSession(ctx, user)
}

// RecoveryLogin consumes an operator-issued link, regardless of the password policy.
func (a *Service) RecoveryLogin(ctx context.Context, token string) (LoginResult, error) {
	user, err := a.accounts.RedeemRecoveryToken(ctx, token)
	if err != nil {
		return LoginResult{}, err
	}
	err = a.accounts.RecordActivity(ctx, user.ID)
	if err != nil {
		return LoginResult{}, err
	}

	return a.startSession(ctx, user)
}

// StartSession signs in an account that another login method has verified.
func (a *Service) StartSession(ctx context.Context, userID string) (session.Credential, error) {
	return a.sessions.Create(ctx, userID)
}

// Authenticate verifies the session and checks the current account state.
func (a *Service) Authenticate(ctx context.Context, cookie string) (session.Principal, error) {
	identity, err := a.sessions.Verify(ctx, cookie)
	if err != nil {
		return session.Principal{}, err
	}
	user, err := a.accounts.Find(ctx, identity.UserID)
	problem, ok := errors.AsType[*account.Error](err)
	if ok && problem.Code == "not_found" {
		return session.Principal{}, failure("session_expired", "Please sign in.")
	}
	if err != nil {
		return session.Principal{}, err
	}
	if user.Status != account.StatusActive {
		return session.Principal{}, failure("session_expired", "Please sign in.")
	}

	err = a.accounts.RecordActivity(ctx, user.ID)
	if err != nil {
		return session.Principal{}, err
	}

	return session.Principal{User: user, SessionID: identity.SessionID, CSRF: identity.CSRF}, nil
}

func (a *Service) startSession(ctx context.Context, user account.User) (LoginResult, error) {
	credential, err := a.sessions.Create(ctx, user.ID)
	if err != nil {
		return LoginResult{}, err
	}

	return LoginResult{User: user, CSRF: credential.CSRF, Cookie: credential.Cookie}, nil
}
