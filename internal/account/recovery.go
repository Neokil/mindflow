package account

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"mindflow/internal/account/storage"
	"time"
)

// RecoveryLifetime bounds how long an operator-issued sign-in link stays valid.
const RecoveryLifetime = 15 * time.Minute

// IssueRecoveryToken creates a single-use sign-in token for an active administrator.
// It is reachable only through the server command line.
func (a *Service) IssueRecoveryToken(ctx context.Context, address string) (string, error) {
	normalized, err := NormalizeEmail(address)
	if err != nil {
		return "", err
	}
	row, err := a.repository.AccountUserByEmail(ctx, normalized)
	if err != nil && !storage.IsNotFound(err) {
		return "", err
	}
	if err != nil || row.Role != RoleAdmin || row.Status != StatusActive {
		return "", invalid("No active administrator has that email address.")
	}
	err = a.repository.RecoveryDeleteUserTokens(ctx, row.ID)
	if err != nil {
		return "", err
	}
	token := newID()
	err = a.repository.RecoveryCreateToken(ctx, storage.RecoveryCreateTokenParams{ID: newID(), UserID: row.ID, TokenHash: recoveryDigest(token), ExpiresAt: time.Now().Add(RecoveryLifetime).Unix()})

	return token, err
}

// RedeemRecoveryToken consumes a sign-in token and returns its administrator.
func (a *Service) RedeemRecoveryToken(ctx context.Context, token string) (User, error) {
	transaction, err := a.repository.Begin(ctx)
	if err != nil {
		return User{}, wrap("begin recovery sign-in", err)
	}
	defer func() { _ = transaction.Rollback() }()
	queries := a.repository.Within(transaction)
	expired := failure("invalid_login", "This sign-in link is invalid or expired.")
	userID, err := queries.RecoveryFindToken(ctx, storage.RecoveryFindTokenParams{TokenHash: recoveryDigest(token), ExpiresAt: time.Now().Unix()})
	if storage.IsNotFound(err) {
		return User{}, expired
	}
	if err != nil {
		return User{}, err
	}
	user, err := a.FindWithin(ctx, transaction, userID)
	if err != nil {
		return User{}, err
	}
	if RequireAdministrator(user) != nil {
		return User{}, expired
	}
	err = queries.RecoveryDeleteUserTokens(ctx, userID)
	if err != nil {
		return User{}, err
	}

	return user, wrap("commit recovery sign-in", transaction.Commit())
}

// CleanupRecovery removes expired operator sign-in links.
func (a *Service) CleanupRecovery(ctx context.Context) error {
	return a.repository.RecoveryDeleteExpiredTokens(ctx)
}

func recoveryDigest(token string) string {
	digest := sha256.Sum256([]byte(token))

	return hex.EncodeToString(digest[:])
}
