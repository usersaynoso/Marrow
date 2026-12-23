package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/usersaynoso/marrow/internal/audit"
	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/netguard"
)

// OIDCClaims are the identity claims Marrow uses.
type OIDCClaims struct {
	Subject  string `json:"sub"`
	Username string `json:"preferred_username"`
	Email    string `json:"email"`
	Name     string `json:"name"`
}

// candidateName picks the local username an identity maps to.
func (c OIDCClaims) candidateName() string {
	if c.Username != "" {
		return c.Username
	}
	return c.Email
}

type oidcFlow struct {
	nonce, verifier, intent, redirect string
	userID                            int64
	expires                           time.Time
}

type oidcRuntime struct {
	mu       sync.Mutex
	provider *oidc.Provider
	issuer   string
	flows    map[string]oidcFlow
}

func newOIDCRuntime() *oidcRuntime { return &oidcRuntime{flows: map[string]oidcFlow{}} }

func (o *oidcRuntime) reset() {
	o.mu.Lock()
	o.provider, o.issuer = nil, ""
	o.mu.Unlock()
}

func randString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *Service) oidcProvider(ctx context.Context, cfg OIDCSettings) (*oidc.Provider, *oauth2.Config, error) {
	if !cfg.Enabled {
		return nil, nil, errors.New("OIDC is not enabled")
	}
	ctx = oidc.ClientContext(ctx, netguard.Default(netguard.LAN))
	s.oidc.mu.Lock()
	defer s.oidc.mu.Unlock()
	if s.oidc.provider == nil || s.oidc.issuer != cfg.Issuer {
		p, err := oidc.NewProvider(ctx, cfg.Issuer)
		if err != nil {
			return nil, nil, fmt.Errorf("OIDC discovery: %w", err)
		}
		s.oidc.provider, s.oidc.issuer = p, cfg.Issuer
	}
	secret, err := s.Box.Decrypt(cfg.ClientSecretEnc)
	if err != nil {
		return nil, nil, err
	}
	return s.oidc.provider, &oauth2.Config{ClientID: cfg.ClientID, ClientSecret: secret, Endpoint: s.oidc.provider.Endpoint(), Scopes: cfg.Scopes}, nil
}

// OIDCAuthURL starts a flow. intent is "login" or "link"; for "link" userID is
// the signed-in account the identity will be attached to.
func (s *Service) OIDCAuthURL(ctx context.Context, redirectURL, intent string, userID int64) (string, error) {
	_, oc, err := s.oidcProvider(ctx, s.Config(ctx).OIDC)
	if err != nil {
		return "", err
	}
	oc.RedirectURL = redirectURL
	state, nonce, verifier := randString(24), randString(24), oauth2.GenerateVerifier()
	s.oidc.mu.Lock()
	now := time.Now()
	for k, f := range s.oidc.flows {
		if f.expires.Before(now) {
			delete(s.oidc.flows, k)
		}
	}
	s.oidc.flows[state] = oidcFlow{nonce: nonce, verifier: verifier, intent: intent, redirect: redirectURL, userID: userID, expires: now.Add(10 * time.Minute)}
	s.oidc.mu.Unlock()
	return oc.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), nil
}

// OIDCExchange completes a flow and returns the verified claims.
func (s *Service) OIDCExchange(ctx context.Context, state, code string) (claims *OIDCClaims, intent string, userID int64, err error) {
	s.oidc.mu.Lock()
	flow, ok := s.oidc.flows[state]
	delete(s.oidc.flows, state)
	s.oidc.mu.Unlock()
	if !ok || flow.expires.Before(time.Now()) {
		return nil, "", 0, errors.New("sign-in expired, please try again")
	}
	cfg := s.Config(ctx).OIDC
	provider, oc, err := s.oidcProvider(ctx, cfg)
	if err != nil {
		return nil, "", 0, err
	}
	oc.RedirectURL = flow.redirect
	ctx = oidc.ClientContext(ctx, netguard.Default(netguard.LAN))
	tok, err := oc.Exchange(ctx, code, oauth2.VerifierOption(flow.verifier))
	if err != nil {
		return nil, "", 0, fmt.Errorf("token exchange: %w", err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return nil, "", 0, errors.New("provider returned no id_token")
	}
	idt, err := provider.Verifier(&oidc.Config{ClientID: cfg.ClientID}).Verify(ctx, raw)
	if err != nil {
		return nil, "", 0, fmt.Errorf("id_token: %w", err)
	}
	if idt.Nonce != flow.nonce {
		return nil, "", 0, errors.New("id_token nonce mismatch")
	}
	var c OIDCClaims
	if err := idt.Claims(&c); err != nil {
		return nil, "", 0, err
	}
	c.Subject = idt.Subject
	return &c, flow.intent, flow.userID, nil
}

// ResolveOIDC maps a verified identity to a local account.
//
//  1. intent "link": attach the identity to the signed-in account.
//  2. A known subject signs straight in.
//  3. Re-bind recovery: an account whose username matches the identity and
//     which an admin has flagged oidc_rebind_allowed takes the new subject.
//  4. Auto-provision, when enabled, creates an account.
func (s *Service) ResolveOIDC(ctx context.Context, c OIDCClaims, intent string, linkUserID int64, ip string) (*User, error) {
	if c.Subject == "" {
		return nil, errors.New("identity has no subject")
	}
	cfg := s.Config(ctx).OIDC
	bySub := func() (*User, error) {
		return scanUser(s.DB.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE oidc_subject = ?`, c.Subject))
	}
	bind := func(id int64) error {
		_, err := s.DB.ExecContext(ctx, `UPDATE users SET oidc_subject = ?, oidc_rebind_allowed = 0, updated_at = ? WHERE id = ?`, c.Subject, db.Now(), id)
		return err
	}
	existing, err := bySub()
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if intent == "link" && linkUserID > 0 {
		if existing != nil && existing.ID != linkUserID {
			return nil, errors.New("that identity is already linked to another account")
		}
		if err := bind(linkUserID); err != nil {
			return nil, err
		}
		audit.Log(ctx, s.DB, audit.Entry{UserID: linkUserID, Action: "auth.oidc_link", IP: ip})
		return s.GetUser(ctx, linkUserID)
	}
	if existing != nil {
		if existing.Disabled {
			return nil, ErrDisabled
		}
		return existing, nil
	}
	name := strings.TrimSpace(c.candidateName())
	if name != "" {
		u, err := s.GetUserByName(ctx, name)
		if err == nil {
			if u.Disabled {
				return nil, ErrDisabled
			}
			if !u.OIDCRebindAllowed {
				return nil, fmt.Errorf("an account named %q exists but is not linked to this identity; an admin must allow OIDC re-bind for it", name)
			}
			if err := bind(u.ID); err != nil {
				return nil, err
			}
			audit.Log(ctx, s.DB, audit.Entry{UserID: u.ID, Actor: u.Username, Action: "auth.oidc_rebind", IP: ip})
			return s.GetUser(ctx, u.ID)
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	if !cfg.AutoProvision {
		return nil, errors.New("no Marrow account is linked to this identity")
	}
	if name == "" {
		return nil, errors.New("identity has no username or email to create an account from")
	}
	u, err := s.CreateUser(ctx, NewUser{Username: name, DisplayName: c.Name, Role: cfg.DefaultRole})
	if err != nil {
		return nil, err
	}
	if err := bind(u.ID); err != nil {
		return nil, err
	}
	audit.Log(ctx, s.DB, audit.Entry{UserID: u.ID, Actor: "system", Action: "user.auto_provision", Target: name, IP: ip, Details: map[string]any{"via": "oidc"}})
	return s.GetUser(ctx, u.ID)
}
