package account

import (
	"context"
	"mindflow/internal/account/storage"
	"time"
)

// ExternalIdentity is a verified identity asserted by an external login provider.
type ExternalIdentity struct {
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
	DisplayName   string
	// Role is the role mandated by the provider, or empty when roles are managed locally.
	Role string
}

// ExternalStatus describes the caller's external login link.
type ExternalStatus struct {
	Linked      bool `json:"linked"`
	HasPassword bool `json:"hasPassword"`
}

// ActivationHook runs in the transaction that creates or activates an account.
type ActivationHook func(ctx context.Context, transaction *storage.Transaction, user User) error

// SignInExternal resolves a provider identity to an active account. Unknown identities
// are linked to the account with the same verified email, or create a new account.
func (a *Service) SignInExternal(ctx context.Context, identity ExternalIdentity, activated ActivationHook) (_ User, err error) {
	defer func() { err = repositoryError(err) }()

	transaction, err := a.repository.Begin(ctx)
	if err != nil {
		return User{}, wrap("begin external sign-in", err)
	}
	defer func() { _ = transaction.Rollback() }()
	queries := a.repository.Within(transaction)
	userID, err := queries.ExternalFindUser(ctx, storage.ExternalFindUserParams{Issuer: identity.Issuer, Subject: identity.Subject})
	isNew := false
	switch {
	case storage.IsNotFound(err):
		userID, isNew, err = a.adoptExternalWithin(ctx, transaction, identity)
		if err != nil {
			return User{}, err
		}
	case err != nil:
		return User{}, err
	}
	user, err := a.FindWithin(ctx, transaction, userID)
	if err != nil {
		return User{}, err
	}
	if user.Status != StatusActive {
		return User{}, failure("account_unavailable", "This account is unavailable.")
	}
	user, err = a.applyRoleWithin(ctx, transaction, user, identity.Role)
	if err != nil {
		return User{}, err
	}
	err = queries.ActivityTouch(ctx, storage.ActivityTouchParams{UserID: user.ID, LastSeen: int(time.Now().Unix())})
	if err != nil {
		return User{}, err
	}
	if isNew && activated != nil {
		err = activated(ctx, transaction, user)
		if err != nil {
			return User{}, err
		}
	}

	return user, wrap("commit external sign-in", transaction.Commit())
}

// adoptExternalWithin links an unknown identity by verified email, creating the account if necessary.
// The boolean result reports that the account was created or activated.
func (a *Service) adoptExternalWithin(ctx context.Context, transaction *storage.Transaction, identity ExternalIdentity) (string, bool, error) {
	if !identity.EmailVerified {
		return "", false, failure("email_unverified", "Your provider has not verified your email address.")
	}
	address, err := NormalizeEmail(identity.Email)
	if err != nil {
		return "", false, failure("email_unverified", "Your provider did not supply a usable email address.")
	}
	queries := a.repository.Within(transaction)
	existing, err := queries.AccountUserByEmail(ctx, address)
	if storage.IsNotFound(err) {
		userID, createErr := a.createExternalWithin(ctx, transaction, address, identity)

		return userID, true, createErr
	}
	if err != nil {
		return "", false, err
	}
	if existing.Status == StatusInactive {
		return "", false, failure("account_unavailable", "This account is unavailable.")
	}
	linked, err := queries.ExternalFindIdentity(ctx, existing.ID)
	if err != nil && !storage.IsNotFound(err) {
		return "", false, err
	}
	// A link to a previous issuer is replaced; another subject of this issuer is not.
	if err == nil && linked.Issuer == identity.Issuer {
		return "", false, failure("identity_conflict", "That account is linked to a different provider identity.")
	}
	invited := existing.Status == StatusInvited
	if invited {
		err = queries.ExternalActivateUser(ctx, existing.ID)
		if err != nil {
			return "", false, err
		}
		err = a.revokeCredentials(ctx, transaction, existing.ID)
		if err != nil {
			return "", false, err
		}
	}
	err = queries.ExternalSetIdentity(ctx, storage.ExternalSetIdentityParams{UserID: existing.ID, Issuer: identity.Issuer, Subject: identity.Subject})

	return existing.ID, invited, err
}

func (a *Service) createExternalWithin(ctx context.Context, transaction *storage.Transaction, address string, identity ExternalIdentity) (string, error) {
	name, err := NormalizeDisplayName(identity.DisplayName)
	if err != nil {
		name = defaultDisplayName(address)
	}
	role := identity.Role
	if role == "" {
		role = RoleUser
	}
	userID := newID()
	queries := a.repository.Within(transaction)
	err = queries.ExternalCreateUser(ctx, storage.ExternalCreateUserParams{ID: userID, Email: address, Role: role, CreatedAt: time.Now().Unix(), DisplayName: name})
	if err != nil {
		return "", err
	}

	return userID, queries.ExternalSetIdentity(ctx, storage.ExternalSetIdentityParams{UserID: userID, Issuer: identity.Issuer, Subject: identity.Subject})
}

// applyRoleWithin synchronizes a provider-mandated role, never removing the last administrator.
func (a *Service) applyRoleWithin(ctx context.Context, transaction *storage.Transaction, user User, role string) (User, error) {
	if role == "" || role == user.Role {
		return user, nil
	}
	queries := a.repository.Within(transaction)
	count, err := queries.AccountCountAdministrators(ctx)
	if err != nil {
		return User{}, err
	}
	// The provider cannot remove the last administrator; that sign-in keeps the role.
	guard := CheckLastAdministrator(user.Role, user.Status, role, user.Status, int(count))
	if guard != nil {
		return user, nil //nolint:nilerr // Keeping the current role is the intended outcome.
	}
	_, err = queries.AccountUpdateUser(ctx, storage.AccountUpdateUserParams{Role: role, Status: user.Status, ID: user.ID})
	user.Role = role

	return user, err
}

// LinkExternal attaches a provider identity to the signed-in account.
func (a *Service) LinkExternal(ctx context.Context, userID string, identity ExternalIdentity) (err error) {
	defer func() { err = repositoryError(err) }()

	transaction, err := a.repository.Begin(ctx)
	if err != nil {
		return wrap("begin identity link", err)
	}
	defer func() { _ = transaction.Rollback() }()
	queries := a.repository.Within(transaction)
	owner, err := queries.ExternalFindUser(ctx, storage.ExternalFindUserParams{Issuer: identity.Issuer, Subject: identity.Subject})
	if err != nil && !storage.IsNotFound(err) {
		return err
	}
	if err == nil && owner != userID {
		return failure("identity_conflict", "That provider identity is linked to another account.")
	}
	err = queries.ExternalSetIdentity(ctx, storage.ExternalSetIdentityParams{UserID: userID, Issuer: identity.Issuer, Subject: identity.Subject})
	if err != nil {
		return err
	}

	return wrap("commit identity link", transaction.Commit())
}

// ExternalLink reports whether the account is linked to the issuer and can use a password.
func (a *Service) ExternalLink(ctx context.Context, userID, issuer string) (ExternalStatus, error) {
	passwords, err := a.repository.ExternalHasPassword(ctx, userID)
	if err != nil {
		return ExternalStatus{}, err
	}
	identity, err := a.repository.ExternalFindIdentity(ctx, userID)
	if err != nil && !storage.IsNotFound(err) {
		return ExternalStatus{}, err
	}

	return ExternalStatus{Linked: err == nil && identity.Issuer == issuer, HasPassword: passwords > 0}, nil
}

// UnlinkExternal removes the provider identity from an account that keeps a password.
func (a *Service) UnlinkExternal(ctx context.Context, userID string) error {
	passwords, err := a.repository.ExternalHasPassword(ctx, userID)
	if err != nil {
		return err
	}
	if passwords == 0 {
		return invalid("Set a password before unlinking: sign out and use \"Forgot password?\".")
	}

	return a.repository.ExternalDeleteIdentity(ctx, userID)
}
