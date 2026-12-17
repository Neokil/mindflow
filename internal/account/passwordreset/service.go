package passwordreset

import (
	"context"
	"mindflow/internal/account"
	"mindflow/internal/account/storage"
	"mindflow/internal/email"
	"time"
)

// LinkConfiguration supplies the configured public URL for credential links.
type LinkConfiguration interface {
	PublicAddress(ctx context.Context) (string, error)
}

// Policy reports whether passwords can be used to sign in.
type Policy interface {
	PasswordLoginEnabled(ctx context.Context) (bool, error)
}

// Service owns reset links and their account/email workflow.
type Service struct {
	repository    *storage.Repository
	accounts      *account.Service
	email         *email.Service
	configuration LinkConfiguration
	policy        Policy
}

// RedeemCommand supplies a one-time credential link and the new password.
type RedeemCommand struct {
	Token    string `json:"token"`
	Password string `json:"password"`
}

const tokenLifetimeSeconds = 3600

// ForgotCommand requests recovery without exposing whether an account exists.
type ForgotCommand struct {
	Email string `json:"email"`
}

// NewService supplies explicit account, delivery and link-configuration collaborators.
func NewService(repository *storage.Repository, accounts *account.Service, delivery *email.Service, configuration LinkConfiguration, policy Policy) *Service {
	return &Service{repository: repository, accounts: accounts, email: delivery, configuration: configuration, policy: policy}
}

// Redeem consumes a reset link and changes the account password atomically.
func (a *Service) Redeem(ctx context.Context, command RedeemCommand) (Completed, error) {
	err := a.requirePasswords(ctx)
	if err != nil {
		return Completed{}, err
	}
	hash, err := a.accounts.HashPassword(command.Password)
	if err != nil {
		return Completed{}, err
	}
	transaction, err := a.repository.Begin(ctx)
	if err != nil {
		return Completed{}, wrap("begin reset redemption", err)
	}
	defer func() { _ = transaction.Rollback() }()
	token, err := a.repository.Within(transaction).PasswordresetFindToken(ctx, storage.PasswordresetFindTokenParams{TokenHash: secretDigest(command.Token), ExpiresAt: time.Now().Unix()})
	if err != nil && !storage.IsNotFound(err) {
		return Completed{}, err
	}
	if err != nil {
		return Completed{}, invalid("This link is invalid or expired. Request a new reset link or ask your administrator to resend the invitation.")
	}
	user, err := a.accounts.FindWithin(ctx, transaction, token)
	if err != nil {
		return Completed{}, err
	}
	if user.Status != "active" {
		return Completed{}, invalid("This link is invalid or expired. Request a new reset link or ask your administrator to resend the invitation.")
	}
	err = a.accounts.SetPasswordWithin(ctx, transaction, user.ID, hash)
	if err != nil {
		return Completed{}, err
	}

	return Completed{OK: true}, wrap("commit reset redemption", transaction.Commit())
}

// Cleanup removes expired reset links.
func (a *Service) Cleanup(ctx context.Context) error {
	return a.repository.PasswordresetDeleteExpiredTokens(ctx)
}

// Forgot queues recovery without exposing whether an active account exists.
func (a *Service) Forgot(ctx context.Context, command ForgotCommand) (Completed, error) {
	err := a.requirePasswords(ctx)
	if err != nil {
		return Completed{}, err
	}
	resourceID, exists, err := a.accounts.ActiveIDByEmail(ctx, command.Email)
	if err != nil {
		return Completed{}, err
	}
	if !exists {
		return Completed{OK: true}, nil
	}
	err = a.requestForUser(ctx, resourceID)

	return Completed{OK: true}, err
}

// AdminReset sends a password reset after checking administrative privileges.
func (a *Service) AdminReset(ctx context.Context, actor account.User, resourceID string) (Completed, error) {
	err := account.RequireAdministrator(actor)
	if err != nil {
		return Completed{}, err
	}
	err = a.requirePasswords(ctx)
	if err != nil {
		return Completed{}, err
	}

	return Completed{OK: true}, a.requestForUser(ctx, resourceID)
}

func (a *Service) issueWithin(ctx context.Context, transaction *storage.Transaction, user account.User, publicURL string) error {
	_, err := a.repository.Within(transaction).PasswordresetDeleteUserTokens(ctx, user.ID)
	if err != nil {
		return err
	}
	token := newID()
	_, err = a.repository.Within(transaction).PasswordresetCreateToken(ctx, storage.PasswordresetCreateTokenParams{ID: newID(), UserID: user.ID, TokenHash: secretDigest(token), ExpiresAt: time.Now().Unix() + tokenLifetimeSeconds})
	if err != nil {
		return err
	}
	subject := "Reset your mindflow password"
	body := subject + "\n\n" + publicURL + "/#reset-password/" + token + "\n\nIf you weren't expecting this email, you can ignore it."

	return a.email.QueueWithin(ctx, transaction, user.ID, "reset", user.Email, subject, body, secretDigest(token))
}

func (a *Service) requestForUser(ctx context.Context, resourceID string) error {
	publicURL, err := a.configuration.PublicAddress(ctx)
	if err != nil {
		return err
	}
	transaction, err := a.repository.Begin(ctx)
	if err != nil {
		return wrap("begin reset issuance", err)
	}
	defer func() { _ = transaction.Rollback() }()
	user, err := a.accounts.FindWithin(ctx, transaction, resourceID)
	if err != nil {
		return err
	}
	if user.Status != "active" {
		return invalid("Account status does not allow this link.")
	}
	err = a.issueWithin(ctx, transaction, user, publicURL)
	if err != nil {
		return err
	}

	return wrap("commit reset issuance", transaction.Commit())
}

func (a *Service) requirePasswords(ctx context.Context) error {
	enabled, err := a.policy.PasswordLoginEnabled(ctx)
	if err == nil && !enabled {
		return failure("password_disabled", "Password sign-in is disabled.")
	}

	return err
}
