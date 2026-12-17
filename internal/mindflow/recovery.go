package mindflow

import (
	"context"
	"mindflow/internal/account"
	"mindflow/internal/installation"
	"mindflow/internal/mindflow/storage"
)

// EnablePasswordLogin is the operator's way back in when the identity provider is unusable.
func EnablePasswordLogin(ctx context.Context, data *storage.Database) error {
	return installation.NewService(data.Installation, nil, installation.Config{}, nil).EnablePasswordLogin(ctx)
}

// AdminLoginLink issues a temporary sign-in link for an existing administrator.
func AdminLoginLink(ctx context.Context, data *storage.Database, address string) (string, error) {
	accounts, err := account.NewService(data.Accounts, data.Email, accountContent{data: data})
	if err != nil {
		return "", err
	}
	publicURL, err := installation.NewService(data.Installation, accounts, installation.Config{}, nil).PublicAddress(ctx)
	if err != nil {
		return "", err
	}
	token, err := accounts.IssueRecoveryToken(ctx, address)
	if err != nil {
		return "", err
	}

	return publicURL + "/#admin-login/" + token, nil
}
