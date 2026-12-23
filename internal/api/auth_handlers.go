package api

import (
	"crypto/subtle"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/secrets"
)

func (s *Server) authRoutes() {
	s.handle("GET /api/v1/status", public, s.getStatus)
	s.handle("POST /api/v1/setup", public, s.postSetup)
	s.handle("POST /api/v1/auth/login", public, s.postLogin)
	s.handle("POST /api/v1/auth/totp", public, s.postLoginTOTP)
	s.handle("POST /api/v1/auth/logout", public, s.postLogout)
	s.handle("GET /api/v1/auth/oidc/start", public, s.getOIDCStart)
	s.handle("GET /api/v1/auth/oidc/callback", public, s.getOIDCCallback)

	s.handle("GET /api/v1/me", auth.RoleViewer, s.getMe)
	s.handle("PATCH /api/v1/me", auth.RoleViewer, s.patchMe)
	s.handle("POST /api/v1/me/password", auth.RoleViewer, s.postMyPassword)
	s.handle("POST /api/v1/me/totp/begin", auth.RoleViewer, s.postTOTPBegin)
	s.handle("POST /api/v1/me/totp/confirm", auth.RoleViewer, s.postTOTPConfirm)
	s.handle("DELETE /api/v1/me/totp", auth.RoleViewer, s.deleteTOTP)
	s.handle("GET /api/v1/me/api-keys", auth.RoleViewer, s.listMyKeys)
	s.handle("POST /api/v1/me/api-keys", auth.RoleViewer, s.createMyKey)
	s.handle("DELETE /api/v1/me/api-keys/{id}", auth.RoleViewer, s.deleteMyKey)

	s.handle("GET /api/v1/users", auth.RoleAdmin, s.listUsers)
	s.handle("POST /api/v1/users", auth.RoleAdmin, s.createUser)
	s.handle("PATCH /api/v1/users/{id}", auth.RoleAdmin, s.patchUser)
	s.handle("POST /api/v1/users/{id}/password", auth.RoleAdmin, s.postUserPassword)
	s.handle("DELETE /api/v1/users/{id}/totp", auth.RoleAdmin, s.deleteUserTOTP)
	s.handle("DELETE /api/v1/users/{id}", auth.RoleAdmin, s.deleteUser)
	s.handle("GET /api/v1/api-keys", auth.RoleAdmin, s.listAllKeys)
	s.handle("DELETE /api/v1/api-keys/{id}", auth.RoleAdmin, s.deleteAnyKey)

	s.handle("GET /api/v1/settings/auth", auth.RoleAdmin, s.getAuthSettings)
	s.handle("PUT /api/v1/settings/auth", auth.RoleAdmin, s.putAuthSettings)
	s.handle("GET /api/v1/audit", auth.RoleAdmin, s.listAudit)
}

// getStatus is the SPA's bootstrap call: what mode are we in, who am I.
func (s *Server) getStatus(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	n, err := s.Auth.UserCount(ctx)
	if err != nil {
		return err
	}
	cfg := s.Auth.Config(ctx)
	out := map[string]any{
		"version":        s.Runtime.Version,
		"setup_required": n == 0,
		"runtime":        s.Runtime,
		"auth": map[string]any{
			"lan_trust":    cfg.LANTrust,
			"oidc_enabled": cfg.OIDC.Enabled,
			"oidc_label":   cfg.OIDC.ButtonLabel,
			"proxy_auth":   cfg.Proxy.Enabled,
		},
		"user": nil,
	}
	if p := principalOf(r); p != nil {
		if u, err := s.Auth.GetUser(ctx, p.UserID); err == nil {
			out["user"] = map[string]any{"account": u, "role": p.Role, "via": p.Via}
		}
	}
	return ok(w, out)
}

// postSetup creates the first admin. It only works while no account exists,
// and only from a local address unless MARROW_SETUP_TOKEN is presented, so a
// fresh instance exposed to the internet cannot be claimed by a stranger.
func (s *Server) postSetup(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in struct {
		Username   string `json:"username"`
		Password   string `json:"password"`
		LANTrust   bool   `json:"lan_trust"`
		SetupToken string `json:"setup_token"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if n, err := s.Auth.UserCount(ctx); err != nil {
		return err
	} else if n > 0 {
		return errf(http.StatusConflict, "setup has already been completed")
	}
	ip, viaProxy := auth.ClientIP(r, s.Auth.TrustedProxies(ctx))
	local := ip.IsValid() && auth.IsLocal(ip) && (viaProxy || !auth.HasForwardingHeaders(r))
	tokenOK := s.Cfg.SetupToken != "" && subtle.ConstantTimeCompare([]byte(in.SetupToken), []byte(s.Cfg.SetupToken)) == 1
	if !local && !tokenOK {
		return errf(http.StatusForbidden, "first-run setup must be done from the local network, or with the MARROW_SETUP_TOKEN value")
	}
	if in.Password == "" {
		return badRequest("a password is required")
	}
	u, err := s.Auth.CreateUser(ctx, auth.NewUser{Username: in.Username, Role: auth.RoleAdmin, Password: in.Password})
	if err != nil {
		return badRequest("%v", err)
	}
	if in.LANTrust {
		cfg := s.Auth.Config(ctx)
		cfg.LANTrust, cfg.LANTrustUserID = true, u.ID
		if err := s.Auth.SaveConfig(ctx, cfg); err != nil {
			return err
		}
	}
	token, err := s.Auth.StartSession(ctx, u.ID, ip.String(), r.UserAgent(), "setup")
	if err != nil {
		return err
	}
	s.setSessionCookie(w, r, token, time.Duration(s.Auth.Config(ctx).SessionDays)*24*time.Hour)
	s.Log.Info("first-run setup complete", "admin", u.Username, "lan_trust", in.LANTrust)
	return ok(w, map[string]any{"user": u})
}

func (s *Server) postLogin(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Username, Password string }
	if err := decode(r, &in); err != nil {
		return err
	}
	ip, _ := auth.ClientIP(r, s.Auth.TrustedProxies(r.Context()))
	res, err := s.Auth.Login(r.Context(), in.Username, in.Password, ip.String(), r.UserAgent())
	if err != nil {
		return err
	}
	if res.TOTPRequired {
		s.setSessionCookie(w, r, res.Token, 5*time.Minute)
		return ok(w, map[string]any{"totp_required": true})
	}
	s.setSessionCookie(w, r, res.Token, time.Duration(s.Auth.Config(r.Context()).SessionDays)*24*time.Hour)
	return ok(w, map[string]any{"user": res.User})
}

func (s *Server) postLoginTOTP(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Code string }
	if err := decode(r, &in); err != nil {
		return err
	}
	c, err := r.Cookie(auth.CookieName)
	if err != nil {
		return auth.ErrInvalidCredentials
	}
	ip, _ := auth.ClientIP(r, s.Auth.TrustedProxies(r.Context()))
	u, err := s.Auth.VerifyTOTP(r.Context(), c.Value, in.Code, ip.String())
	if err != nil {
		return err
	}
	s.setSessionCookie(w, r, c.Value, time.Duration(s.Auth.Config(r.Context()).SessionDays)*24*time.Hour)
	return ok(w, map[string]any{"user": u})
}

func (s *Server) postLogout(w http.ResponseWriter, r *http.Request) error {
	if c, err := r.Cookie(auth.CookieName); err == nil {
		s.Auth.Logout(r.Context(), c.Value)
	}
	s.clearSessionCookie(w, r)
	return noContent(w)
}

func (s *Server) oidcRedirect(r *http.Request) string {
	return s.externalURL(r) + "/api/v1/auth/oidc/callback"
}

func (s *Server) getOIDCStart(w http.ResponseWriter, r *http.Request) error {
	intent, userID := "login", int64(0)
	if r.URL.Query().Get("intent") == "link" {
		p := principalOf(r)
		if p == nil {
			return errf(http.StatusUnauthorized, "sign in before linking an identity")
		}
		intent, userID = "link", p.UserID
	}
	u, err := s.Auth.OIDCAuthURL(r.Context(), s.oidcRedirect(r), intent, userID)
	if err != nil {
		return badRequest("%v", err)
	}
	http.Redirect(w, r, u, http.StatusFound)
	return nil
}

func (s *Server) getOIDCCallback(w http.ResponseWriter, r *http.Request) error {
	fail := func(msg string) error {
		http.Redirect(w, r, "/login?error="+url.QueryEscape(msg), http.StatusFound)
		return nil
	}
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		return fail("The identity provider refused the sign-in: " + e)
	}
	claims, intent, userID, err := s.Auth.OIDCExchange(r.Context(), q.Get("state"), q.Get("code"))
	if err != nil {
		s.Log.Warn("OIDC sign-in failed", "err", err)
		return fail(err.Error())
	}
	ip, _ := auth.ClientIP(r, s.Auth.TrustedProxies(r.Context()))
	u, err := s.Auth.ResolveOIDC(r.Context(), *claims, intent, userID, ip.String())
	if err != nil {
		return fail(err.Error())
	}
	if intent == "link" {
		http.Redirect(w, r, "/settings/account?linked=1", http.StatusFound)
		return nil
	}
	token, err := s.Auth.StartSession(r.Context(), u.ID, ip.String(), r.UserAgent(), "oidc")
	if err != nil {
		return err
	}
	s.setSessionCookie(w, r, token, time.Duration(s.Auth.Config(r.Context()).SessionDays)*24*time.Hour)
	http.Redirect(w, r, "/", http.StatusFound)
	return nil
}

// ------------------------------------------------------------------- me

func (s *Server) getMe(w http.ResponseWriter, r *http.Request) error {
	p := principalOf(r)
	u, err := s.Auth.GetUser(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"account": u, "role": p.Role, "via": p.Via})
}

func (s *Server) patchMe(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Username     *string `json:"username"`
		DisplayName  *string `json:"display_name"`
		ThemeMode    *string `json:"theme_mode"`
		ReducedGlass *bool   `json:"reduced_glass"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	p := principalOf(r)
	// Only admins rename themselves: for everyone else an admin does it.
	if in.Username != nil && p.Role != auth.RoleAdmin {
		return errf(http.StatusForbidden, "Only an admin can change a username.")
	}
	before := p.Username
	u, err := s.Auth.UpdateUser(r.Context(), p.UserID, auth.UserPatch{Username: in.Username, DisplayName: in.DisplayName, ThemeMode: in.ThemeMode, ReducedGlass: in.ReducedGlass})
	if err != nil {
		return badRequest("%v", err)
	}
	if u.Username != before {
		s.audit(r, "user.rename", u.Username, map[string]any{"from": before})
	}
	return ok(w, u)
}

func (s *Server) postMyPassword(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	p := principalOf(r)
	u, err := s.Auth.GetUser(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	if u.HasPassword && !s.Auth.CheckPassword(r.Context(), p.UserID, in.Current) {
		return errf(http.StatusForbidden, "current password is incorrect")
	}
	if err := s.Auth.SetPassword(r.Context(), p.UserID, in.New, p.SessionID); err != nil {
		return badRequest("%v", err)
	}
	s.audit(r, "auth.password_change", u.Username, nil)
	return noContent(w)
}

func (s *Server) postTOTPBegin(w http.ResponseWriter, r *http.Request) error {
	secret, uri, err := s.Auth.BeginTOTP(r.Context(), principalOf(r).UserID)
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"secret": secret, "uri": uri})
}

func (s *Server) postTOTPConfirm(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Code string }
	if err := decode(r, &in); err != nil {
		return err
	}
	if err := s.Auth.ConfirmTOTP(r.Context(), principalOf(r).UserID, in.Code); err != nil {
		return err
	}
	s.audit(r, "auth.totp_enable", "", nil)
	return noContent(w)
}

func (s *Server) deleteTOTP(w http.ResponseWriter, r *http.Request) error {
	if err := s.Auth.DisableTOTP(r.Context(), principalOf(r).UserID); err != nil {
		return err
	}
	s.audit(r, "auth.totp_disable", "", nil)
	return noContent(w)
}

func (s *Server) listMyKeys(w http.ResponseWriter, r *http.Request) error {
	keys, err := s.Auth.ListAPIKeys(r.Context(), principalOf(r).UserID, false)
	if err != nil {
		return err
	}
	return ok(w, keys)
}

func (s *Server) createMyKey(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Name, Scope string }
	if err := decode(r, &in); err != nil {
		return err
	}
	u, err := s.Auth.GetUser(r.Context(), principalOf(r).UserID)
	if err != nil {
		return err
	}
	k, err := s.Auth.CreateAPIKey(r.Context(), u, in.Name, in.Scope)
	if err != nil {
		return badRequest("%v", err)
	}
	s.audit(r, "apikey.create", in.Name, map[string]any{"scope": in.Scope})
	return ok(w, k)
}

func (s *Server) deleteMyKey(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	if err := s.Auth.DeleteAPIKey(r.Context(), id, principalOf(r).UserID, false); err != nil {
		return err
	}
	s.audit(r, "apikey.delete", r.PathValue("id"), nil)
	return noContent(w)
}

// ---------------------------------------------------------------- admin

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) error {
	us, err := s.Auth.ListUsers(r.Context())
	if err != nil {
		return err
	}
	return ok(w, us)
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) error {
	var in auth.NewUser
	if err := decode(r, &in); err != nil {
		return err
	}
	u, err := s.Auth.CreateUser(r.Context(), in)
	if err != nil {
		return badRequest("%v", err)
	}
	s.audit(r, "user.create", u.Username, map[string]any{"role": u.Role})
	return ok(w, u)
}

func (s *Server) patchUser(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	var in auth.UserPatch
	if err := decode(r, &in); err != nil {
		return err
	}
	u, err := s.Auth.UpdateUser(r.Context(), id, in)
	if err != nil {
		if err == auth.ErrLastAdmin || err == auth.ErrNotFound {
			return err
		}
		return badRequest("%v", err)
	}
	s.audit(r, "user.update", u.Username, map[string]any{"role": u.Role, "disabled": u.Disabled})
	return ok(w, u)
}

func (s *Server) postUserPassword(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	var in struct{ Password string }
	if err := decode(r, &in); err != nil {
		return err
	}
	u, err := s.Auth.GetUser(r.Context(), id)
	if err != nil {
		return err
	}
	if err := s.Auth.SetPassword(r.Context(), id, in.Password, ""); err != nil {
		return badRequest("%v", err)
	}
	s.audit(r, "user.password_reset", u.Username, nil)
	return noContent(w)
}

func (s *Server) deleteUserTOTP(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	if err := s.Auth.DisableTOTP(r.Context(), id); err != nil {
		return err
	}
	s.audit(r, "user.totp_reset", r.PathValue("id"), nil)
	return noContent(w)
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	if id == principalOf(r).UserID {
		return badRequest("you cannot delete your own account")
	}
	u, err := s.Auth.GetUser(r.Context(), id)
	if err != nil {
		return err
	}
	if err := s.Auth.DeleteUser(r.Context(), id); err != nil {
		return err
	}
	s.audit(r, "user.delete", u.Username, nil)
	return noContent(w)
}

func (s *Server) listAllKeys(w http.ResponseWriter, r *http.Request) error {
	keys, err := s.Auth.ListAPIKeys(r.Context(), 0, true)
	if err != nil {
		return err
	}
	return ok(w, keys)
}

func (s *Server) deleteAnyKey(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	if err := s.Auth.DeleteAPIKey(r.Context(), id, 0, true); err != nil {
		return err
	}
	s.audit(r, "apikey.delete", r.PathValue("id"), nil)
	return noContent(w)
}

// authSettingsView is auth.Settings as the admin UI sees it: the OIDC client
// secret is write-only.
type authSettingsView struct {
	auth.Settings
	OIDCClientSecret string `json:"oidc_client_secret"`
}

func (s *Server) getAuthSettings(w http.ResponseWriter, r *http.Request) error {
	cfg := s.Auth.Config(r.Context())
	v := authSettingsView{Settings: cfg}
	if cfg.OIDC.ClientSecretEnc != "" {
		v.OIDCClientSecret = secrets.Mask
	}
	v.OIDC.ClientSecretEnc = ""
	return ok(w, v)
}

func (s *Server) putAuthSettings(w http.ResponseWriter, r *http.Request) error {
	var in authSettingsView
	if err := decode(r, &in); err != nil {
		return err
	}
	cur := s.Auth.Config(r.Context())
	cfg := in.Settings
	switch in.OIDCClientSecret {
	case secrets.Mask:
		cfg.OIDC.ClientSecretEnc = cur.OIDC.ClientSecretEnc
	case "":
		cfg.OIDC.ClientSecretEnc = ""
	default:
		enc, err := s.Box.Encrypt(in.OIDCClientSecret)
		if err != nil {
			return err
		}
		cfg.OIDC.ClientSecretEnc = enc
	}
	if cfg.LANTrust && cfg.LANTrustUserID == 0 {
		cfg.LANTrustUserID = principalOf(r).UserID
	}
	if err := s.Auth.SaveConfig(r.Context(), cfg); err != nil {
		return badRequest("%v", err)
	}
	s.audit(r, "settings.auth", "", map[string]any{"lan_trust": cfg.LANTrust, "oidc": cfg.OIDC.Enabled, "proxy": cfg.Proxy.Enabled, "trusted_proxies": cfg.TrustedProxies})
	return s.getAuthSettings(w, r)
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) error {
	limit := min(max(queryInt(r, "limit", 100), 1), 500)
	// Parsed as 64-bit so paging works on 32-bit machines too.
	before := int64(math.MaxInt64)
	if v, err := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64); err == nil && v > 0 {
		before = v
	}
	rows, err := s.DB.Rows(r.Context(), `SELECT id, user_id, actor, action, target, details, ip, created_at FROM audit_log WHERE id < ? ORDER BY id DESC LIMIT ?`,
		before, limit)
	if err != nil {
		return err
	}
	return ok(w, rows)
}
