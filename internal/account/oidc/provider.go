package oidc

import (
	"context"
	"encoding/json"
	"mindflow/internal/account"
	"net/http"
	"slices"
	"strings"
	"time"

	coreos "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const providerTimeout = 15 * time.Second

// providerContext bounds every outbound request to the identity provider.
func providerContext(ctx context.Context) context.Context {
	return coreos.ClientContext(ctx, &http.Client{Timeout: providerTimeout})
}

func discover(ctx context.Context, issuer string) (*coreos.Provider, error) {
	provider, err := coreos.NewProvider(providerContext(ctx), issuer)

	return provider, wrap("discover provider", err)
}

func client(provider *coreos.Provider, config Config, redirect string) *oauth2.Config {
	scopes := []string{coreos.ScopeOpenID, "profile", "email"}
	if config.AdminGroup != "" {
		scopes = append(scopes, "groups")
	}

	return &oauth2.Config{ClientID: config.ClientID, ClientSecret: config.ClientSecret, Endpoint: provider.Endpoint(), RedirectURL: redirect, Scopes: scopes}
}

// exchange redeems an authorization code and returns the verified identity.
func exchange(ctx context.Context, config Config, redirect, code string, pending flow) (account.ExternalIdentity, error) {
	ctx = providerContext(ctx)
	provider, err := discover(ctx, config.Issuer)
	if err != nil {
		return account.ExternalIdentity{}, err
	}
	token, err := client(provider, config, redirect).Exchange(ctx, code, oauth2.VerifierOption(pending.verifier))
	if err != nil {
		return account.ExternalIdentity{}, wrap("exchange code", err)
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return account.ExternalIdentity{}, failure("provider", "The provider returned no ID token.")
	}
	verified, err := provider.Verifier(&coreos.Config{ClientID: config.ClientID}).Verify(ctx, raw)
	if err != nil {
		return account.ExternalIdentity{}, wrap("verify ID token", err)
	}
	if verified.Nonce != pending.nonce || verified.Subject == "" {
		return account.ExternalIdentity{}, failure("provider", "The ID token does not belong to this sign-in.")
	}
	claims := map[string]any{}
	err = verified.Claims(&claims)
	if err != nil {
		return account.ExternalIdentity{}, wrap("read ID token claims", err)
	}
	err = mergeUserInfo(ctx, provider, token, verified.Subject, claims)
	if err != nil {
		return account.ExternalIdentity{}, err
	}

	return identity(config, verified.Subject, claims), nil
}

// mergeUserInfo adds claims that providers such as Authelia leave out of the ID token.
func mergeUserInfo(ctx context.Context, provider *coreos.Provider, token *oauth2.Token, subject string, claims map[string]any) error {
	if provider.UserInfoEndpoint() == "" {
		return nil
	}
	info, err := provider.UserInfo(ctx, oauth2.StaticTokenSource(token))
	if err != nil {
		return wrap("read user info", err)
	}
	if info.Subject != subject {
		return failure("provider", "The provider returned a different user.")
	}
	var raw json.RawMessage
	err = info.Claims(&raw)
	if err != nil {
		return wrap("read user info claims", err)
	}

	return wrap("decode user info claims", json.Unmarshal(raw, &claims))
}

func identity(config Config, subject string, claims map[string]any) account.ExternalIdentity {
	text := func(name string) string {
		value, _ := claims[name].(string)

		return strings.TrimSpace(value)
	}
	name := text("name")
	if name == "" {
		name = text("preferred_username")
	}
	verified := claims["email_verified"]
	result := account.ExternalIdentity{Issuer: config.Issuer, Subject: subject, Email: text("email"), EmailVerified: verified == true || verified == "true", DisplayName: name}
	if config.AdminGroup != "" {
		// A missing claim means no groups, so removed administrators lose the role.
		result.Role = account.RoleUser
		if slices.Contains(groups(claims[config.GroupsClaim]), config.AdminGroup) {
			result.Role = account.RoleAdmin
		}
	}

	return result
}

func groups(claim any) []string {
	switch value := claim.(type) {
	case string:
		return []string{value}
	case []any:
		result := make([]string, 0, len(value))
		for _, entry := range value {
			if name, ok := entry.(string); ok {
				result = append(result, name)
			}
		}

		return result
	default:
		return nil
	}
}
