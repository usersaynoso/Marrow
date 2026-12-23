// Package audit writes the append-only audit log.
package audit

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/usersaynoso/marrow/internal/db"
)

// Entry is one audited action.
type Entry struct {
	UserID  int64
	Actor   string // username, "cli" or "system"
	Action  string // e.g. auth.login, auth.reset, user.update
	Target  string
	Details map[string]any
	IP      string
}

// Log records e. Failures are logged, never returned: auditing must not break
// the action it describes.
func Log(ctx context.Context, d *db.DB, e Entry) {
	details := "{}"
	if e.Details != nil {
		if b, err := json.Marshal(e.Details); err == nil {
			details = string(b)
		}
	}
	var uid any
	if e.UserID > 0 {
		uid = e.UserID
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO audit_log (user_id, actor, action, target, details, ip, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		uid, e.Actor, e.Action, e.Target, details, e.IP, db.Now()); err != nil {
		slog.Error("audit log write failed", "action", e.Action, "err", err)
	}
}
