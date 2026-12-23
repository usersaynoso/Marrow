package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/logx"
	"github.com/usersaynoso/marrow/internal/secrets"
)

// resource describes a configuration table exposed as plain CRUD. Table and
// column names come only from these static definitions, never from a request.
type resource struct {
	name   string // URL segment
	table  string
	cols   []string // writable columns
	bools  []string // INTEGER columns exposed as booleans
	jsons  []string // TEXT columns holding JSON, exposed parsed
	config bool     // has a config_enc column, exposed as a masked "config" object
	read   auth.Role
	write  auth.Role
	order  string
	stamp  string // column set to the current time on create

	// validate may reject or adjust a row before it is written. cfg is the
	// merged clear-text config (nil when the resource has none).
	validate func(r *http.Request, row map[string]any, cfg map[string]any) error
	// changed runs after a successful write; op is create, update or delete.
	changed func(ctx context.Context, id int64, op string)
	// decorate adds computed fields to a row before it is returned.
	decorate func(ctx context.Context, row map[string]any)
	// canDelete may refuse a delete with a reason.
	canDelete func(ctx context.Context, id int64) error
}

func (s *Server) registerResource(rs resource) {
	base := "/api/v1/" + rs.name
	s.handle("GET "+base, rs.read, func(w http.ResponseWriter, r *http.Request) error {
		rows, err := s.DB.Rows(r.Context(), `SELECT * FROM `+rs.table+` ORDER BY `+rs.order)
		if err != nil {
			return err
		}
		for _, row := range rows {
			s.present(r.Context(), rs, row)
		}
		return ok(w, rows)
	})
	s.handle("GET "+base+"/{id}", rs.read, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		row, err := s.resourceRow(r.Context(), rs, id)
		if err != nil {
			return err
		}
		return ok(w, row)
	})
	s.handle("POST "+base, rs.write, func(w http.ResponseWriter, r *http.Request) error {
		return s.writeResource(w, r, rs, 0)
	})
	s.handle("PUT "+base+"/{id}", rs.write, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		return s.writeResource(w, r, rs, id)
	})
	s.handle("DELETE "+base+"/{id}", rs.write, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if rs.canDelete != nil {
			if err := rs.canDelete(r.Context(), id); err != nil {
				return err
			}
		}
		res, err := s.DB.ExecContext(r.Context(), `DELETE FROM `+rs.table+` WHERE id = ?`, id)
		if err != nil {
			if strings.Contains(err.Error(), "FOREIGN KEY") {
				return errf(http.StatusConflict, "this is still in use and cannot be deleted")
			}
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errNotFound
		}
		s.audit(r, rs.name+".delete", fmt.Sprint(id), nil)
		if rs.changed != nil {
			rs.changed(r.Context(), id, "delete")
		}
		return noContent(w)
	})
}

func (s *Server) resourceRow(ctx context.Context, rs resource, id int64) (map[string]any, error) {
	row, found, err := s.DB.Row(ctx, `SELECT * FROM `+rs.table+` WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errNotFound
	}
	s.present(ctx, rs, row)
	return row, nil
}

// storedConfig decrypts a row's config for internal use.
func (s *Server) storedConfig(enc any) map[string]any {
	cfg := map[string]any{}
	if str, _ := enc.(string); str != "" {
		if err := s.Box.DecryptJSON(str, &cfg); err != nil {
			s.Log.Warn("could not decrypt stored config", "err", err)
		}
	}
	return cfg
}

// present turns a raw row into its API form: secrets masked, encrypted
// columns dropped, booleans and JSON columns given their real types.
func (s *Server) present(ctx context.Context, rs resource, row map[string]any) {
	if rs.config {
		row["config"] = secrets.MaskMap(s.storedConfig(row["config_enc"]))
	}
	for k := range row {
		if strings.HasSuffix(k, "_enc") {
			delete(row, k)
		}
	}
	for _, b := range rs.bools {
		if v, ok := row[b].(int64); ok {
			row[b] = v != 0
		}
	}
	for _, j := range rs.jsons {
		if str, ok := row[j].(string); ok && str != "" {
			row[j] = json.RawMessage(str)
		}
	}
	if rs.decorate != nil {
		rs.decorate(ctx, row)
	}
}

func (s *Server) writeResource(w http.ResponseWriter, r *http.Request, rs resource, id int64) error {
	ctx := r.Context()
	var in map[string]any
	if err := decode(r, &in); err != nil {
		return err
	}
	row := map[string]any{}
	for _, c := range rs.cols {
		v, present := in[c]
		if !present {
			continue
		}
		switch t := v.(type) {
		case bool:
			if t {
				v = 1
			} else {
				v = 0
			}
		case map[string]any, []any:
			if !slices.Contains(rs.jsons, c) {
				return badRequest("%s must be a scalar", c)
			}
			b, _ := json.Marshal(t)
			v = string(b)
		case float64:
			if t == float64(int64(t)) {
				v = int64(t)
			}
		}
		row[c] = v
	}
	var cfg map[string]any
	if rs.config {
		stored := map[string]any{}
		if id > 0 {
			var enc string
			if err := s.DB.QueryRowContext(ctx, `SELECT config_enc FROM `+rs.table+` WHERE id = ?`, id).Scan(&enc); err != nil {
				return errNotFound
			}
			stored = s.storedConfig(enc)
		}
		if incoming, ok := in["config"].(map[string]any); ok {
			cfg = secrets.MergeMasked(incoming, stored)
		} else {
			cfg = stored
		}
		for k, v := range cfg {
			if str, ok := v.(string); ok && secrets.IsSecretKey(k) {
				logx.RegisterSecret(str)
			}
		}
	}
	if rs.validate != nil {
		if err := rs.validate(r, row, cfg); err != nil {
			return err
		}
	}
	if rs.config {
		enc, err := s.Box.EncryptJSON(cfg)
		if err != nil {
			return err
		}
		row["config_enc"] = enc
	}
	op := "update"
	if id == 0 {
		op = "create"
		if rs.stamp != "" {
			row[rs.stamp] = db.Now()
		}
		if len(row) == 0 {
			return badRequest("nothing to create")
		}
		cols := make([]string, 0, len(row))
		args := make([]any, 0, len(row))
		for c, v := range row {
			cols = append(cols, c)
			args = append(args, v)
		}
		res, err := s.DB.ExecContext(ctx, `INSERT INTO `+rs.table+` (`+strings.Join(cols, ", ")+`) VALUES (`+strings.TrimSuffix(strings.Repeat("?, ", len(cols)), ", ")+`)`, args...)
		if err != nil {
			return constraintErr(err)
		}
		id, _ = res.LastInsertId()
	} else if len(row) > 0 {
		sets := make([]string, 0, len(row))
		args := make([]any, 0, len(row)+1)
		for c, v := range row {
			sets = append(sets, c+" = ?")
			args = append(args, v)
		}
		args = append(args, id)
		res, err := s.DB.ExecContext(ctx, `UPDATE `+rs.table+` SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
		if err != nil {
			return constraintErr(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errNotFound
		}
	}
	s.audit(r, rs.name+"."+op, fmt.Sprint(id), nil)
	if rs.changed != nil {
		rs.changed(ctx, id, op)
	}
	out, err := s.resourceRow(ctx, rs, id)
	if err != nil {
		return err
	}
	return ok(w, out)
}

func constraintErr(err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "UNIQUE"):
		return errf(http.StatusConflict, "that name is already in use")
	case strings.Contains(msg, "NOT NULL"), strings.Contains(msg, "CHECK"):
		return badRequest("a required field is missing or invalid")
	case strings.Contains(msg, "FOREIGN KEY"):
		return badRequest("a referenced item does not exist")
	}
	return err
}
