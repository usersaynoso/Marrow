// Package auth implements Marrow's authentication modes (LAN trust, local
// credentials with optional TOTP, OIDC, reverse-proxy header), sessions,
// scoped API keys, RBAC and break-glass recovery.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"

	"github.com/usersaynoso/marrow/internal/audit"
	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/settings"
)

type Role string

const (
	RoleViewer    Role = "viewer"
	RoleRequester Role = "requester"
	RoleEditor    Role = "editor"
	RoleAdmin     Role = "admin"
)

var roleLevel = map[Role]int{RoleViewer: 1, RoleRequester: 2, RoleEditor: 3, RoleAdmin: 4}

// Valid reports whether r is a known role.
func (r Role) Valid() bool { return roleLevel[r] > 0 }

// AtLeast reports whether r has at least the privileges of min.
func (r Role) AtLeast(min Role) bool { return roleLevel[r] >= roleLevel[min] && roleLevel[r] > 0 }

// API key scopes and the role each one grants.
var scopeRole = map[string]Role{"read": RoleViewer, "request": RoleRequester, "admin": RoleAdmin}

var (
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrRateLimited        = errors.New("too many attempts, try again shortly")
	ErrDisabled           = errors.New("account is disabled")
	ErrTOTPRequired       = errors.New("two-factor code required")
	ErrInvalidTOTP        = errors.New("invalid two-factor code")
	ErrNotFound           = errors.New("not found")
	ErrLastAdmin          = errors.New("cannot remove the last enabled admin")
)

// ProxySettings configures reverse-proxy header authentication.
type ProxySettings struct {
	Enabled       bool   `json:"enabled"`
	UserHeader    string `json:"user_header"`
	AutoProvision bool   `json:"auto_provision"`
	DefaultRole   Role   `json:"default_role"`
}

// OIDCSettings configures single sign-on.
type OIDCSettings struct {
	Enabled         bool     `json:"enabled"`
	Issuer          string   `json:"issuer"`
	ClientID        string   `json:"client_id"`
	ClientSecretEnc string   `json:"client_secret_enc,omitempty"`
	Scopes          []string `json:"scopes"`
	AutoProvision   bool     `json:"auto_provision"`
	DefaultRole     Role     `json:"default_role"`
	ButtonLabel     string   `json:"button_label"`
}

// Settings is the stored auth configuration (settings key "auth").
type Settings struct {
	LANTrust       bool          `json:"lan_trust"`
	LANTrustUserID int64         `json:"lan_trust_user_id"`
	TrustedProxies []string      `json:"trusted_proxies"`
	Proxy          ProxySettings `json:"proxy"`
	OIDC           OIDCSettings  `json:"oidc"`
	Argon2         Argon2Params  `json:"argon2"`
	SessionDays    int           `json:"session_days"`
}

const SettingsKey = "auth"

// User is an account as exposed to the API. Secrets never appear here.
type User struct {
	ID                int64  `json:"id"`
	Username          string `json:"username"`
	DisplayName       string `json:"display_name"`
	Role              Role   `json:"role"`
	HasPassword       bool   `json:"has_password"`
	TOTPEnabled       bool   `json:"totp_enabled"`
	OIDCLinked        bool   `json:"oidc_linked"`
	OIDCRebindAllowed bool   `json:"oidc_rebind_allowed"`
	ThemeMode         string `json:"theme_mode"`
	ReducedGlass      bool   `json:"reduced_glass"`
	RequestQuota      *int   `json:"request_quota"`
	QuotaDays         int    `json:"quota_days"`
	AutoApprove       bool   `json:"auto_approve"`
	Disabled          bool   `json:"disabled"`
	CreatedAt         int64  `json:"created_at"`
}

// Principal is the authenticated caller of a request.
type Principal struct {
	UserID    int64  `json:"user_id"`
	Username  string `json:"username"`
	Role      Role   `json:"role"`
	Via       string `json:"via"` // session, apikey, proxy, lan
	IP        string `json:"-"`
	SessionID string `json:"-"`
}

// Service is the auth engine.
type Service struct {
	DB       *db.DB
	Settings *settings.Store
	Box      *secrets.Box

	LoginLimiter *Limiter // per IP and per username
	oidc         *oidcRuntime
	now          func() time.Time
}

func NewService(d *db.DB, st *settings.Store, box *secrets.Box) *Service {
	return &Service{DB: d, Settings: st, Box: box, LoginLimiter: NewLimiter(10, 10), oidc: newOIDCRuntime(), now: time.Now}
}

// Config returns the stored auth settings with defaults applied.
func (s *Service) Config(ctx context.Context) Settings {
	c := Settings{Argon2: DefaultArgon2, SessionDays: 30}
	c.Proxy.UserHeader = "Remote-User"
	c.Proxy.DefaultRole = RoleRequester
	c.OIDC.DefaultRole = RoleRequester
	c.OIDC.Scopes = []string{"openid", "profile", "email"}
	c.OIDC.ButtonLabel = "Sign in with SSO"
	_, _ = s.Settings.Get(ctx, SettingsKey, &c)
	c.Argon2 = c.Argon2.normalised()
	if c.SessionDays < 1 {
		c.SessionDays = 30
	}
	if c.Proxy.UserHeader == "" {
		c.Proxy.UserHeader = "Remote-User"
	}
	return c
}

// SaveConfig validates and stores auth settings.
func (s *Service) SaveConfig(ctx context.Context, c Settings) error {
	if _, err := ParseCIDRs(c.TrustedProxies); err != nil {
		return fmt.Errorf("trusted proxies: %w", err)
	}
	if c.Proxy.Enabled && len(c.TrustedProxies) == 0 {
		return errors.New("reverse-proxy header auth needs at least one trusted proxy CIDR")
	}
	for _, r := range []Role{c.Proxy.DefaultRole, c.OIDC.DefaultRole} {
		if r != "" && !r.Valid() {
			return fmt.Errorf("unknown role %q", r)
		}
	}
	if c.OIDC.Enabled && (c.OIDC.Issuer == "" || c.OIDC.ClientID == "") {
		return errors.New("OIDC needs an issuer and a client id")
	}
	s.oidc.reset()
	return s.Settings.Set(ctx, SettingsKey, c)
}

// TrustedProxies returns the parsed trusted proxy CIDRs.
func (s *Service) TrustedProxies(ctx context.Context) []netip.Prefix {
	p, _ := ParseCIDRs(s.Config(ctx).TrustedProxies)
	return p
}

// ----------------------------------------------------------------- users

const userCols = `id, username, display_name, role, password_hash_argon2id != '', totp_enabled, oidc_subject IS NOT NULL, oidc_rebind_allowed, theme_mode, reduced_glass, request_quota, quota_days, auto_approve, disabled, created_at`

type scanner interface{ Scan(dest ...any) error }

func scanUser(sc scanner) (*User, error) {
	var u User
	var quota sql.NullInt64
	if err := sc.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.HasPassword, &u.TOTPEnabled, &u.OIDCLinked, &u.OIDCRebindAllowed, &u.ThemeMode, &u.ReducedGlass, &quota, &u.QuotaDays, &u.AutoApprove, &u.Disabled, &u.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if quota.Valid {
		q := int(quota.Int64)
		u.RequestQuota = &q
	}
	return &u, nil
}

func (s *Service) UserCount(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Service) GetUser(ctx context.Context, id int64) (*User, error) {
	return scanUser(s.DB.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
}

func (s *Service) GetUserByName(ctx context.Context, name string) (*User, error) {
	return scanUser(s.DB.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE username = ?`, name))
}

func (s *Service) ListUsers(ctx context.Context) ([]*User, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+userCols+` FROM users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

var usernameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$`)

// NewUser describes an account to create. Password may be empty for accounts
// that only sign in through OIDC or a proxy header.
type NewUser struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        Role   `json:"role"`
	Password    string `json:"password"`
}

func (s *Service) CreateUser(ctx context.Context, n NewUser) (*User, error) {
	n.Username = strings.TrimSpace(n.Username)
	if !usernameRe.MatchString(n.Username) {
		return nil, errors.New("username must be 1-64 characters: letters, digits, . _ @ -")
	}
	if n.Role == "" {
		n.Role = RoleViewer
	}
	if !n.Role.Valid() {
		return nil, fmt.Errorf("unknown role %q", n.Role)
	}
	hash := ""
	if n.Password != "" {
		if err := ValidatePassword(n.Password); err != nil {
			return nil, err
		}
		var err error
		if hash, err = HashPassword(n.Password, s.Config(ctx).Argon2); err != nil {
			return nil, err
		}
	}
	now := db.Now()
	res, err := s.DB.ExecContext(ctx, `INSERT INTO users (username, display_name, role, password_hash_argon2id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		n.Username, n.DisplayName, n.Role, hash, now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, errors.New("that username is taken")
		}
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.GetUser(ctx, id)
}

// UserPatch is a partial update; nil fields are left alone.
type UserPatch struct {
	Username          *string `json:"username"`
	DisplayName       *string `json:"display_name"`
	Role              *Role   `json:"role"`
	ThemeMode         *string `json:"theme_mode"`
	ReducedGlass      *bool   `json:"reduced_glass"`
	RequestQuota      *int    `json:"request_quota"`
	ClearQuota        bool    `json:"clear_quota"`
	QuotaDays         *int    `json:"quota_days"`
	AutoApprove       *bool   `json:"auto_approve"`
	Disabled          *bool   `json:"disabled"`
	OIDCRebindAllowed *bool   `json:"oidc_rebind_allowed"`
	UnlinkOIDC        bool    `json:"unlink_oidc"`
}

func (s *Service) enabledAdmins(ctx context.Context, excluding int64) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE role = 'admin' AND disabled = 0 AND id != ?`, excluding).Scan(&n)
	return n, err
}

func (s *Service) UpdateUser(ctx context.Context, id int64, p UserPatch) (*User, error) {
	cur, err := s.GetUser(ctx, id)
	if err != nil {
		return nil, err
	}
	demotes := (p.Role != nil && *p.Role != RoleAdmin) || (p.Disabled != nil && *p.Disabled)
	if cur.Role == RoleAdmin && !cur.Disabled && demotes {
		if n, err := s.enabledAdmins(ctx, id); err != nil {
			return nil, err
		} else if n == 0 {
			return nil, ErrLastAdmin
		}
	}
	var sets []string
	var args []any
	add := func(col string, v any) { sets = append(sets, col+" = ?"); args = append(args, v) }
	if p.Username != nil {
		name := strings.TrimSpace(*p.Username)
		if !usernameRe.MatchString(name) {
			return nil, errors.New("username must be 1-64 characters: letters, digits, . _ @ -")
		}
		if name != cur.Username {
			add("username", name)
		}
	}
	if p.DisplayName != nil {
		add("display_name", *p.DisplayName)
	}
	if p.Role != nil {
		if !p.Role.Valid() {
			return nil, fmt.Errorf("unknown role %q", *p.Role)
		}
		add("role", *p.Role)
	}
	if p.ThemeMode != nil {
		if *p.ThemeMode != "light" && *p.ThemeMode != "dark" && *p.ThemeMode != "auto" {
			return nil, errors.New("theme_mode must be light, dark or auto")
		}
		add("theme_mode", *p.ThemeMode)
	}
	if p.ReducedGlass != nil {
		add("reduced_glass", *p.ReducedGlass)
	}
	if p.ClearQuota {
		add("request_quota", nil)
	} else if p.RequestQuota != nil {
		add("request_quota", *p.RequestQuota)
	}
	if p.QuotaDays != nil && *p.QuotaDays > 0 {
		add("quota_days", *p.QuotaDays)
	}
	if p.AutoApprove != nil {
		add("auto_approve", *p.AutoApprove)
	}
	if p.Disabled != nil {
		add("disabled", *p.Disabled)
	}
	if p.OIDCRebindAllowed != nil {
		add("oidc_rebind_allowed", *p.OIDCRebindAllowed)
	}
	if p.UnlinkOIDC {
		add("oidc_subject", nil)
	}
	if len(sets) > 0 {
		add("updated_at", db.Now())
		args = append(args, id)
		if _, err := s.DB.ExecContext(ctx, `UPDATE users SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return nil, errors.New("that username is taken")
			}
			return nil, err
		}
	}
	if p.Disabled != nil && *p.Disabled {
		_, _ = s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id)
	}
	return s.GetUser(ctx, id)
}

func (s *Service) DeleteUser(ctx context.Context, id int64) error {
	cur, err := s.GetUser(ctx, id)
	if err != nil {
		return err
	}
	if cur.Role == RoleAdmin && !cur.Disabled {
		if n, err := s.enabledAdmins(ctx, id); err != nil {
			return err
		} else if n == 0 {
			return ErrLastAdmin
		}
	}
	_, err = s.DB.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
	return err
}

// SetPassword stores a new password and ends every other session.
func (s *Service) SetPassword(ctx context.Context, id int64, password, keepSession string) error {
	if err := ValidatePassword(password); err != nil {
		return err
	}
	hash, err := HashPassword(password, s.Config(ctx).Argon2)
	if err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE users SET password_hash_argon2id = ?, updated_at = ? WHERE id = ?`, hash, db.Now(), id); err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id != ?`, id, keepSession)
	return err
}

// CheckPassword verifies a user's current password.
func (s *Service) CheckPassword(ctx context.Context, id int64, password string) bool {
	var hash string
	if err := s.DB.QueryRowContext(ctx, `SELECT password_hash_argon2id FROM users WHERE id = ?`, id).Scan(&hash); err != nil || hash == "" {
		return false
	}
	return VerifyPassword(password, hash)
}

// -------------------------------------------------------------- sessions

const CookieName = "marrow_session"

func newToken() (token, id string) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, hashToken(token)
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *Service) createSession(ctx context.Context, userID int64, totpPending bool, ip, ua string) (string, error) {
	token, id := newToken()
	now := s.now()
	ttl := time.Duration(s.Config(ctx).SessionDays) * 24 * time.Hour
	if totpPending {
		ttl = 5 * time.Minute
	}
	if len(ua) > 300 {
		ua = ua[:300]
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO sessions (id, user_id, totp_pending, ip, user_agent, created_at, last_seen_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, userID, totpPending, ip, ua, now.Unix(), now.Unix(), now.Add(ttl).Unix())
	return token, err
}

// dummyHash keeps login timing the same for unknown usernames.
var dummyHash, _ = HashPassword("marrow-timing-equaliser", DefaultArgon2)

// LoginResult is what a password login produces.
type LoginResult struct {
	Token        string
	TOTPRequired bool
	User         *User
}

// Login checks a username and password. When the account has TOTP enabled the
// returned session is pending until VerifyTOTP succeeds.
func (s *Service) Login(ctx context.Context, username, password, ip, ua string) (*LoginResult, error) {
	username = strings.TrimSpace(username)
	if !s.LoginLimiter.Allow("ip:"+ip) || !s.LoginLimiter.Allow("user:"+strings.ToLower(username)) {
		audit.Log(ctx, s.DB, audit.Entry{Actor: username, Action: "auth.login_rate_limited", IP: ip})
		return nil, ErrRateLimited
	}
	var id int64
	var hash string
	var disabled bool
	err := s.DB.QueryRowContext(ctx, `SELECT id, password_hash_argon2id, disabled FROM users WHERE username = ?`, username).Scan(&id, &hash, &disabled)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && hash == "") {
		VerifyPassword(password, dummyHash)
		audit.Log(ctx, s.DB, audit.Entry{Actor: username, Action: "auth.login_failed", IP: ip})
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if !VerifyPassword(password, hash) {
		audit.Log(ctx, s.DB, audit.Entry{UserID: id, Actor: username, Action: "auth.login_failed", IP: ip})
		return nil, ErrInvalidCredentials
	}
	if disabled {
		return nil, ErrDisabled
	}
	cfg := s.Config(ctx)
	if NeedsRehash(hash, cfg.Argon2) {
		if nh, err := HashPassword(password, cfg.Argon2); err == nil {
			_, _ = s.DB.ExecContext(ctx, `UPDATE users SET password_hash_argon2id = ? WHERE id = ?`, nh, id)
		}
	}
	u, err := s.GetUser(ctx, id)
	if err != nil {
		return nil, err
	}
	token, err := s.createSession(ctx, id, u.TOTPEnabled, ip, ua)
	if err != nil {
		return nil, err
	}
	if !u.TOTPEnabled {
		s.LoginLimiter.Reset("user:" + strings.ToLower(username))
		audit.Log(ctx, s.DB, audit.Entry{UserID: id, Actor: u.Username, Action: "auth.login", IP: ip, Details: map[string]any{"via": "password"}})
	}
	return &LoginResult{Token: token, TOTPRequired: u.TOTPEnabled, User: u}, nil
}

// VerifyTOTP completes a pending session with a six-digit code.
func (s *Service) VerifyTOTP(ctx context.Context, token, code, ip string) (*User, error) {
	sid := hashToken(token)
	var userID int64
	var pending bool
	var exp int64
	err := s.DB.QueryRowContext(ctx, `SELECT user_id, totp_pending, expires_at FROM sessions WHERE id = ?`, sid).Scan(&userID, &pending, &exp)
	if err != nil || !pending || exp < s.now().Unix() {
		return nil, ErrInvalidCredentials
	}
	if !s.LoginLimiter.Allow(fmt.Sprintf("totp:%d", userID)) {
		return nil, ErrRateLimited
	}
	ok, err := s.checkTOTP(ctx, userID, code)
	if err != nil {
		return nil, err
	}
	if !ok {
		audit.Log(ctx, s.DB, audit.Entry{UserID: userID, Action: "auth.totp_failed", IP: ip})
		return nil, ErrInvalidTOTP
	}
	ttl := time.Duration(s.Config(ctx).SessionDays) * 24 * time.Hour
	if _, err := s.DB.ExecContext(ctx, `UPDATE sessions SET totp_pending = 0, expires_at = ? WHERE id = ?`, s.now().Add(ttl).Unix(), sid); err != nil {
		return nil, err
	}
	u, err := s.GetUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	s.LoginLimiter.Reset(fmt.Sprintf("totp:%d", userID))
	audit.Log(ctx, s.DB, audit.Entry{UserID: userID, Actor: u.Username, Action: "auth.login", IP: ip, Details: map[string]any{"via": "password+totp"}})
	return u, nil
}

func (s *Service) checkTOTP(ctx context.Context, userID int64, code string) (bool, error) {
	var enc string
	if err := s.DB.QueryRowContext(ctx, `SELECT totp_secret_enc FROM users WHERE id = ?`, userID).Scan(&enc); err != nil {
		return false, err
	}
	secret, err := s.Box.Decrypt(enc)
	if err != nil || secret == "" {
		return false, err
	}
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	return totp.ValidateCustom(code, secret, s.now(), totp.ValidateOpts{Period: 30, Skew: 1, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
}

// BeginTOTP generates a secret for enrolment. It is stored but not enabled
// until ConfirmTOTP proves the user's authenticator has it.
func (s *Service) BeginTOTP(ctx context.Context, userID int64) (secret, uri string, err error) {
	u, err := s.GetUser(ctx, userID)
	if err != nil {
		return "", "", err
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "Marrow", AccountName: u.Username})
	if err != nil {
		return "", "", err
	}
	enc, err := s.Box.Encrypt(key.Secret())
	if err != nil {
		return "", "", err
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE users SET totp_secret_enc = ?, totp_enabled = 0 WHERE id = ?`, enc, userID); err != nil {
		return "", "", err
	}
	return key.Secret(), key.URL(), nil
}

func (s *Service) ConfirmTOTP(ctx context.Context, userID int64, code string) error {
	ok, err := s.checkTOTP(ctx, userID, code)
	if err != nil {
		return err
	}
	if !ok {
		return ErrInvalidTOTP
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE users SET totp_enabled = 1 WHERE id = ?`, userID)
	return err
}

func (s *Service) DisableTOTP(ctx context.Context, userID int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET totp_enabled = 0, totp_secret_enc = '' WHERE id = ?`, userID)
	return err
}

// StartSession creates a full session for an already-verified user (OIDC).
func (s *Service) StartSession(ctx context.Context, userID int64, ip, ua, via string) (string, error) {
	token, err := s.createSession(ctx, userID, false, ip, ua)
	if err == nil {
		audit.Log(ctx, s.DB, audit.Entry{UserID: userID, Action: "auth.login", IP: ip, Details: map[string]any{"via": via}})
	}
	return token, err
}

func (s *Service) Logout(ctx context.Context, token string) {
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, hashToken(token))
}

// PurgeSessions deletes expired sessions.
func (s *Service) PurgeSessions(ctx context.Context) {
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, s.now().Unix())
}

// -------------------------------------------------------------- API keys

// APIKey is a key as listed to its owner. The key itself is shown once.
type APIKey struct {
	ID         int64  `json:"id"`
	UserID     int64  `json:"user_id"`
	Name       string `json:"name"`
	Prefix     string `json:"prefix"`
	Scope      string `json:"scope"`
	CreatedAt  int64  `json:"created_at"`
	LastUsedAt *int64 `json:"last_used_at"`
	Key        string `json:"key,omitempty"`
}

// CreateAPIKey mints a key. A key can never grant more than its owner's role.
func (s *Service) CreateAPIKey(ctx context.Context, owner *User, name, scope string) (*APIKey, error) {
	role, ok := scopeRole[scope]
	if !ok {
		return nil, errors.New("scope must be read, request or admin")
	}
	if !owner.Role.AtLeast(role) {
		return nil, fmt.Errorf("your role cannot create a %q key", scope)
	}
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("name is required")
	}
	raw, _ := newToken()
	key := "mrw_" + raw
	now := db.Now()
	res, err := s.DB.ExecContext(ctx, `INSERT INTO api_keys (user_id, name, key_hash, key_prefix, scope, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		owner.ID, name, hashToken(key), key[:10], scope, now)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &APIKey{ID: id, UserID: owner.ID, Name: name, Prefix: key[:10], Scope: scope, CreatedAt: now, Key: key}, nil
}

func (s *Service) ListAPIKeys(ctx context.Context, userID int64, all bool) ([]*APIKey, error) {
	q := `SELECT id, user_id, name, key_prefix, scope, created_at, last_used_at FROM api_keys`
	var args []any
	if !all {
		q += ` WHERE user_id = ?`
		args = append(args, userID)
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY created_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*APIKey{}
	for rows.Next() {
		var k APIKey
		var last sql.NullInt64
		if err := rows.Scan(&k.ID, &k.UserID, &k.Name, &k.Prefix, &k.Scope, &k.CreatedAt, &last); err != nil {
			return nil, err
		}
		if last.Valid {
			k.LastUsedAt = &last.Int64
		}
		out = append(out, &k)
	}
	return out, rows.Err()
}

func (s *Service) DeleteAPIKey(ctx context.Context, id, userID int64, anyOwner bool) error {
	q, args := `DELETE FROM api_keys WHERE id = ?`, []any{id}
	if !anyOwner {
		q += ` AND user_id = ?`
		args = append(args, userID)
	}
	res, err := s.DB.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// --------------------------------------------------------- authentication

// ExtractAPIKey finds a key in the X-Api-Key header, a Bearer token or the
// apikey query parameter (needed by calendar feeds and *arr-style clients).
func ExtractAPIKey(r *http.Request) string {
	if k := r.Header.Get("X-Api-Key"); k != "" {
		return k
	}
	if a := r.Header.Get("Authorization"); len(a) > 7 && strings.EqualFold(a[:7], "bearer ") {
		return strings.TrimSpace(a[7:])
	}
	return r.URL.Query().Get("apikey")
}

// Authenticate resolves the caller of r, or nil when the request carries no
// valid credentials. The order is API key, session cookie, trusted proxy
// header, then LAN trust.
func (s *Service) Authenticate(r *http.Request) (*Principal, error) {
	ctx := r.Context()
	cfg := s.Config(ctx)
	trusted, _ := ParseCIDRs(cfg.TrustedProxies)
	ip, viaProxy := ClientIP(r, trusted)
	ipStr := ip.String()

	if key := ExtractAPIKey(r); key != "" {
		var p Principal
		var scope string
		var keyID int64
		var disabled bool
		err := s.DB.QueryRowContext(ctx, `SELECT k.id, k.scope, u.id, u.username, u.role, u.disabled FROM api_keys k JOIN users u ON u.id = k.user_id WHERE k.key_hash = ?`, hashToken(key)).
			Scan(&keyID, &scope, &p.UserID, &p.Username, &p.Role, &disabled)
		if err == nil && !disabled {
			if r := scopeRole[scope]; roleLevel[r] < roleLevel[p.Role] {
				p.Role = r
			}
			p.Via, p.IP = "apikey", ipStr
			_, _ = s.DB.ExecContext(ctx, `UPDATE api_keys SET last_used_at = ? WHERE id = ? AND (last_used_at IS NULL OR last_used_at < ?)`, s.now().Unix(), keyID, s.now().Unix()-60)
			return &p, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		return nil, nil // a bad key never falls through to weaker modes
	}

	if c, err := r.Cookie(CookieName); err == nil && c.Value != "" {
		sid := hashToken(c.Value)
		var p Principal
		var exp, lastSeen int64
		var pending, disabled bool
		err := s.DB.QueryRowContext(ctx, `SELECT u.id, u.username, u.role, u.disabled, s.expires_at, s.last_seen_at, s.totp_pending FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id = ?`, sid).
			Scan(&p.UserID, &p.Username, &p.Role, &disabled, &exp, &lastSeen, &pending)
		if err == nil && !disabled && !pending && exp > s.now().Unix() {
			if s.now().Unix()-lastSeen > 300 {
				_, _ = s.DB.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE id = ?`, s.now().Unix(), sid)
			}
			p.Via, p.IP, p.SessionID = "session", ipStr, sid
			return &p, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}

	// Header auth: only when the TCP peer is a trusted proxy.
	if cfg.Proxy.Enabled && viaProxyPeer(r, trusted) {
		if name := strings.TrimSpace(r.Header.Get(cfg.Proxy.UserHeader)); name != "" {
			u, err := s.GetUserByName(ctx, name)
			if errors.Is(err, ErrNotFound) && cfg.Proxy.AutoProvision {
				u, err = s.CreateUser(ctx, NewUser{Username: name, Role: cfg.Proxy.DefaultRole})
				if err == nil {
					audit.Log(ctx, s.DB, audit.Entry{UserID: u.ID, Actor: "system", Action: "user.auto_provision", Target: name, IP: ipStr, Details: map[string]any{"via": "proxy"}})
				}
			}
			if err == nil && !u.Disabled {
				return &Principal{UserID: u.ID, Username: u.Username, Role: u.Role, Via: "proxy", IP: ipStr}, nil
			}
			if err != nil && !errors.Is(err, ErrNotFound) {
				return nil, err
			}
		}
	}

	// LAN trust: the resolved client must be local. A request that carries
	// forwarding headers from a peer we do not trust has passed through an
	// unknown proxy, so its origin cannot be established and it is refused.
	if cfg.LANTrust && ip.IsValid() && IsLocal(ip) && (viaProxy || !HasForwardingHeaders(r)) {
		u, err := s.lanUser(ctx, cfg)
		if err == nil && u != nil && !u.Disabled {
			return &Principal{UserID: u.ID, Username: u.Username, Role: u.Role, Via: "lan", IP: ipStr}, nil
		}
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	return nil, nil
}

func viaProxyPeer(r *http.Request, trusted []netip.Prefix) bool {
	remote := RemoteIP(r)
	return remote.IsValid() && inPrefixes(remote, trusted)
}

func (s *Service) lanUser(ctx context.Context, cfg Settings) (*User, error) {
	if cfg.LANTrustUserID > 0 {
		return s.GetUser(ctx, cfg.LANTrustUserID)
	}
	return scanUser(s.DB.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE role = 'admin' AND disabled = 0 ORDER BY id LIMIT 1`))
}

// ------------------------------------------------------------ break-glass

// ResetResult reports what the break-glass reset did.
type ResetResult struct {
	Username string
	Created  bool
	Password string // set only when one was generated
}

// BreakGlassReset is the host/CLI recovery path. It gives the named account
// (or the first admin) a new password, admin role, no TOTP and no sessions,
// and can also turn off modes that may have locked everyone out.
func (s *Service) BreakGlassReset(ctx context.Context, username, password string, disableSSO bool) (*ResetResult, error) {
	res := &ResetResult{}
	if password == "" {
		b := make([]byte, 15)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		password = base64.RawURLEncoding.EncodeToString(b)
		res.Password = password
	}
	if err := ValidatePassword(password); err != nil {
		return nil, err
	}
	var u *User
	var err error
	if username == "" {
		u, err = scanUser(s.DB.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE role = 'admin' ORDER BY id LIMIT 1`))
		if errors.Is(err, ErrNotFound) {
			username = "admin"
		}
	} else {
		u, err = s.GetUserByName(ctx, username)
	}
	if errors.Is(err, ErrNotFound) {
		if u, err = s.CreateUser(ctx, NewUser{Username: username, Role: RoleAdmin, Password: password}); err != nil {
			return nil, err
		}
		res.Created = true
	} else if err != nil {
		return nil, err
	}
	hash, err := HashPassword(password, s.Config(ctx).Argon2)
	if err != nil {
		return nil, err
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE users SET password_hash_argon2id = ?, role = 'admin', disabled = 0, totp_enabled = 0, totp_secret_enc = '', updated_at = ? WHERE id = ?`, hash, db.Now(), u.ID); err != nil {
		return nil, err
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, u.ID); err != nil {
		return nil, err
	}
	if disableSSO {
		cfg := s.Config(ctx)
		cfg.OIDC.Enabled, cfg.Proxy.Enabled = false, false
		if err := s.Settings.Set(ctx, SettingsKey, cfg); err != nil {
			return nil, err
		}
	}
	res.Username = u.Username
	audit.Log(ctx, s.DB, audit.Entry{UserID: u.ID, Actor: "cli", Action: "auth.reset", Target: u.Username, Details: map[string]any{"created": res.Created, "sso_disabled": disableSSO}})
	return res, nil
}
