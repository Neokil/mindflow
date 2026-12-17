package installation

import (
	"context"
	"encoding/json"
	"mindflow/internal/account/oidc"
)

// storedSettings keeps provider settings apart from the server and email form.
type storedSettings struct {
	Settings

	OIDC oidc.Config `json:"oidc"`
}

// OIDC returns the provider configuration and the public application URL.
func (a *Service) OIDC(ctx context.Context) (oidc.Config, string, error) {
	stored, err := a.stored(ctx)

	return stored.OIDC, stored.PublicURL, repositoryError(err)
}

// SaveOIDC replaces the provider configuration without touching other settings.
func (a *Service) SaveOIDC(ctx context.Context, config oidc.Config) error {
	return a.modify(ctx, func(stored *storedSettings) error {
		stored.OIDC = config

		return nil
	})
}

// PasswordLoginEnabled reports whether local accounts may sign in with passwords.
func (a *Service) PasswordLoginEnabled(ctx context.Context) (bool, error) {
	initialized, err := a.Initialized(ctx)
	if err != nil || !initialized {
		return true, err
	}
	stored, err := a.stored(ctx)

	return stored.OIDC.PasswordLoginEnabled(), err
}

// EnablePasswordLogin restores password sign-in from the server command line.
func (a *Service) EnablePasswordLogin(ctx context.Context) error {
	return a.modify(ctx, func(stored *storedSettings) error {
		stored.OIDC.DisablePasswordLogin = false

		return nil
	})
}

func (a *Service) stored(ctx context.Context) (storedSettings, error) {
	var stored storedSettings
	raw, err := a.repository.InstallationSettings(ctx)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &stored)
	}

	return stored, wrap("read settings", err)
}

// modify applies a change to the settings document in one transaction.
func (a *Service) modify(ctx context.Context, change func(*storedSettings) error) error {
	transaction, err := a.repository.Begin(ctx)
	if err != nil {
		return wrap("begin settings update", err)
	}
	defer func() { _ = transaction.Rollback() }()
	raw, err := a.repository.Within(transaction).InstallationSettings(ctx)
	if err != nil {
		return err
	}
	var stored storedSettings
	err = json.Unmarshal([]byte(raw), &stored)
	if err != nil {
		return wrap("decode settings", err)
	}
	err = change(&stored)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		return wrap("encode settings", err)
	}
	_, err = a.repository.Within(transaction).InstallationUpdateSettings(ctx, string(encoded))
	if err != nil {
		return err
	}

	return wrap("commit settings update", transaction.Commit())
}
