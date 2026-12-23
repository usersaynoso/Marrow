// Package api is Marrow's versioned REST + SSE surface, the compatibility
// shims and the embedded SPA host.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/app"
	"github.com/usersaynoso/marrow/internal/audit"
	"github.com/usersaynoso/marrow/internal/auth"
)

// Server routes HTTP requests.
type Server struct {
	*app.App
	mux        *http.ServeMux
	apiLimiter *auth.Limiter
	static     fs.FS

	// deleteItemFiles removes an item's files from storage; set once the
	// storage layer is up.
	deleteItemFiles func(ctx context.Context, itemID int64) error

	importJob importJob
}

// HTTPError carries a status code to the client.
type HTTPError struct {
	Code    int
	Message string
}

func (e *HTTPError) Error() string { return e.Message }

func errf(code int, format string, args ...any) error {
	return &HTTPError{Code: code, Message: fmt.Sprintf(format, args...)}
}

func badRequest(format string, args ...any) error {
	return errf(http.StatusBadRequest, format, args...)
}

var errNotFound = &HTTPError{Code: http.StatusNotFound, Message: "not found"}

type ctxKey int

const principalKey ctxKey = 1

// principalOf returns the authenticated caller, or nil on public routes.
func principalOf(r *http.Request) *auth.Principal {
	p, _ := r.Context().Value(principalKey).(*auth.Principal)
	return p
}

// handlerFunc is a handler that returns an error instead of writing one.
type handlerFunc func(w http.ResponseWriter, r *http.Request) error

// public marks a route that needs no authentication.
const public auth.Role = ""

// New builds the server and registers every route.
func New(a *app.App, static fs.FS) *Server {
	s := &Server{App: a, mux: http.NewServeMux(), apiLimiter: auth.NewLimiter(1200, 300), static: static}
	s.routes()
	return s
}

// Handler returns the root handler with global middleware applied.
func (s *Server) Handler() http.Handler {
	return s.recoverer(s.securityHeaders(compatPaths(s.mux)))
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func ok(w http.ResponseWriter, v any) error {
	writeJSON(w, http.StatusOK, v)
	return nil
}

func noContent(w http.ResponseWriter) error {
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// decode reads a JSON body of at most 4 MiB.
func decode(r *http.Request, v any) error {
	body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 4<<20))
	if err != nil {
		return badRequest("request body too large or unreadable")
	}
	if len(body) == 0 {
		return badRequest("request body is empty")
	}
	if err := json.Unmarshal(body, v); err != nil {
		return badRequest("invalid JSON: %v", err)
	}
	return nil
}

func pathID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id < 1 {
		return 0, errNotFound
	}
	return id, nil
}

func queryInt(r *http.Request, name string, def int) int {
	if v, err := strconv.Atoi(r.URL.Query().Get(name)); err == nil {
		return v
	}
	return def
}

func (s *Server) writeErr(w http.ResponseWriter, r *http.Request, err error) {
	var he *HTTPError
	switch {
	case errors.As(err, &he):
		writeJSON(w, he.Code, map[string]any{"error": he.Message})
	case errors.Is(err, auth.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
	case errors.Is(err, auth.ErrRateLimited):
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
	case errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrInvalidTOTP):
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
	case errors.Is(err, auth.ErrDisabled), errors.Is(err, auth.ErrLastAdmin):
		writeJSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
	case errors.Is(err, context.Canceled):
		// client went away
	default:
		s.Log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "internal error"})
	}
}

// csrfSafe reports whether a state-changing request is safe from cross-site
// forgery. Requests authenticated by an API key are exempt: a browser never
// attaches one on its own. Everything else (cookie, LAN trust, proxy header)
// is ambient authority, so the SPA's custom header is required; a cross-site
// page cannot set it without a CORS preflight, which Marrow never grants.
func csrfSafe(r *http.Request, p *auth.Principal) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if p != nil && p.Via == "apikey" {
		return true
	}
	if r.Header.Get("X-Requested-With") != "marrow" {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	return true
}

// handle registers a route. min is the least role allowed; `public` routes
// skip authentication but are still rate limited and CSRF checked.
func (s *Server) handle(pattern string, min auth.Role, h handlerFunc) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		ip, _ := auth.ClientIP(r, s.Auth.TrustedProxies(r.Context()))
		if allowed, wait := s.apiLimiter.AllowRetry(ip.String()); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate limit exceeded"})
			return
		}
		p, err := s.Auth.Authenticate(r)
		if err != nil {
			s.writeErr(w, r, err)
			return
		}
		if !csrfSafe(r, p) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "missing X-Requested-With header"})
			return
		}
		if min != public {
			if p == nil {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "authentication required"})
				return
			}
			if !p.Role.AtLeast(min) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "your role does not allow this"})
				return
			}
		}
		if p != nil {
			r = r.WithContext(context.WithValue(r.Context(), principalKey, p))
		}
		if err := h(w, r); err != nil {
			s.writeErr(w, r, err)
		}
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.Log.Error("panic in handler", "path", r.URL.Path, "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "internal error"})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		// frame-src stays open: portal tabs embed the user's own services.
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob: https:; media-src 'self' blob:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; connect-src 'self'; worker-src 'self' blob:; frame-src *; frame-ancestors 'self'; base-uri 'self'; form-action 'self'")
		if s.Cfg.DevCORS != "" && r.Header.Get("Origin") == s.Cfg.DevCORS {
			h.Set("Access-Control-Allow-Origin", s.Cfg.DevCORS)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Access-Control-Allow-Headers", "Content-Type, X-Requested-With, X-Api-Key")
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// audit records an action by the request's principal.
func (s *Server) audit(r *http.Request, action, target string, details map[string]any) {
	e := audit.Entry{Action: action, Target: target, Details: details}
	if p := principalOf(r); p != nil {
		e.UserID, e.Actor, e.IP = p.UserID, p.Username, p.IP
	}
	audit.Log(r.Context(), s.DB, e)
}

// externalURL is the base URL clients reach Marrow on.
func (s *Server) externalURL(r *http.Request) string {
	if s.Cfg.BaseURL != "" {
		return s.Cfg.BaseURL
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host := r.Host
	if _, viaProxy := auth.ClientIP(r, s.Auth.TrustedProxies(r.Context())); viaProxy {
		if p := r.Header.Get("X-Forwarded-Proto"); p == "http" || p == "https" {
			scheme = p
		}
		if h := r.Header.Get("X-Forwarded-Host"); h != "" {
			host = h
		}
	}
	return scheme + "://" + host
}

func (s *Server) secureCookies(r *http.Request) bool {
	return strings.HasPrefix(s.externalURL(r), "https://")
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: auth.CookieName, Value: token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: s.secureCookies(r), MaxAge: int(maxAge.Seconds()),
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: auth.CookieName, Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.secureCookies(r), MaxAge: -1})
}

// spa serves the embedded single-page app, falling back to index.html for
// client-side routes.
func (s *Server) spa(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	if f, err := s.static.Open(name); err == nil {
		st, _ := f.Stat()
		f.Close()
		if st != nil && !st.IsDir() {
			if strings.HasPrefix(name, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			http.ServeFileFS(w, r, s.static, name)
			return
		}
	}
	if _, err := fs.Stat(s.static, "index.html"); err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, "Marrow is running, but the web interface has not been built. Run `make web` and rebuild.\n")
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFileFS(w, r, s.static, "index.html")
}
