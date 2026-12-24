package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/trakt"
)

// traktErr maps Trakt trouble onto useful HTTP answers.
func traktErr(err error) error {
	var wait *trakt.WaitError
	switch {
	case errors.Is(err, trakt.ErrNotOffered):
		return errf(http.StatusPreconditionFailed, "%v", err)
	case errors.Is(err, trakt.ErrNotLinked):
		return errNotFound
	case errors.Is(err, trakt.ErrNoAttempt), errors.Is(err, trakt.ErrExpired), errors.Is(err, trakt.ErrDenied):
		return errf(http.StatusGone, "%v", err)
	case errors.As(err, &wait), errors.Is(err, trakt.ErrUnavailable), errors.Is(err, trakt.ErrApp), errors.Is(err, trakt.ErrSignedOut):
		return errf(http.StatusBadGateway, "%v", err)
	}
	return err
}

// traktRoutes connect people to their own Trakt accounts. Each person sees
// and changes only their own link; no answer ever carries a token.
func (s *Server) traktRoutes() {
	status := func(w http.ResponseWriter, r *http.Request) error {
		link, err := s.Trakt.Status(r.Context(), principalOf(r).UserID)
		if err != nil {
			return err
		}
		app, ready := s.Trakt.App(r.Context())
		return ok(w, map[string]any{"ready": ready, "off": s.Trakt.Config(r.Context()).Off, "has_app": app.ClientID != "", "link": link})
	}
	s.handle("GET /api/v1/me/trakt", auth.RoleViewer, status)
	// Begin: Trakt gives a code to type in on its own site.
	s.handle("POST /api/v1/me/trakt/link", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		p := principalOf(r)
		a, err := s.Trakt.Begin(r.Context(), p.UserID, p.SessionID)
		if err != nil {
			return traktErr(err)
		}
		return ok(w, a)
	})
	// Complete: asked again and again until the code has been approved.
	s.handle("POST /api/v1/me/trakt/link/check", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			ID string `json:"id"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		p := principalOf(r)
		err := s.Trakt.Finish(r.Context(), p.UserID, p.SessionID, in.ID)
		if errors.Is(err, trakt.ErrPending) {
			return ok(w, map[string]any{"linked": false})
		}
		if err != nil {
			return traktErr(err)
		}
		s.audit(r, "trakt.link", p.Username, nil)
		s.Trakt.Start(p.UserID)
		return ok(w, map[string]any{"linked": true})
	})
	s.handle("POST /api/v1/me/trakt/sync", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		uid := principalOf(r).UserID
		if link, err := s.Trakt.Status(r.Context(), uid); err != nil {
			return err
		} else if link == nil {
			return errNotFound
		}
		if _, ready := s.Trakt.App(r.Context()); !ready {
			return traktErr(trakt.ErrNotOffered)
		}
		s.Trakt.Start(uid)
		w.WriteHeader(http.StatusAccepted)
		return nil
	})
	s.handle("DELETE /api/v1/me/trakt", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		p := principalOf(r)
		if err := s.Trakt.Unlink(r.Context(), p.UserID); err != nil {
			return traktErr(err)
		}
		s.audit(r, "trakt.unlink", p.Username, nil)
		return noContent(w)
	})

	type view struct {
		Enabled  bool   `json:"enabled"`
		ClientID string `json:"client_id"`
		Secret   string `json:"client_secret"`
		Redirect string `json:"redirect_uri"`
		BuiltIn  bool   `json:"built_in"` // this build has an app of its own
	}
	get := func(w http.ResponseWriter, r *http.Request) error {
		c := s.Trakt.Config(r.Context())
		v := view{Enabled: !c.Off, ClientID: c.ClientID, Redirect: c.Redirect, BuiltIn: s.Trakt.BuiltIn != ""}
		if c.SecretEnc != "" {
			v.Secret = secrets.Mask
		}
		if v.Redirect == "" {
			v.Redirect = trakt.DefaultRedirect
		}
		return ok(w, v)
	}
	s.handle("GET /api/v1/settings/trakt", auth.RoleAdmin, get)
	s.handle("PUT /api/v1/settings/trakt", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in view
		if err := decode(r, &in); err != nil {
			return err
		}
		cur := s.Trakt.Config(r.Context())
		c := trakt.Settings{Off: !in.Enabled, ClientID: strings.TrimSpace(in.ClientID), Redirect: strings.TrimSpace(in.Redirect)}
		secret := strings.TrimSpace(in.Secret)
		if strings.ContainsAny(c.ClientID+c.Redirect+secret, " \t\r\n") || max(len(c.ClientID), len(c.Redirect), len(secret)) > 500 {
			return badRequest("that does not look like a Trakt client ID, secret or redirect address")
		}
		switch {
		case c.ClientID == "": // the built-in app has no secret and a redirect of its own
			c.Redirect = ""
		case secret == secrets.Mask:
			// A secret belongs to one app and must not be sent for another.
			if c.ClientID == cur.ClientID {
				c.SecretEnc = cur.SecretEnc
			}
		case secret != "":
			enc, err := s.Box.Encrypt(secret)
			if err != nil {
				return err
			}
			c.SecretEnc = enc
		}
		if err := s.Settings.Set(r.Context(), trakt.SettingsKey, c); err != nil {
			return err
		}
		s.audit(r, "settings.trakt", "", map[string]any{"enabled": in.Enabled, "own_app": c.ClientID != ""})
		return get(w, r)
	})
}
