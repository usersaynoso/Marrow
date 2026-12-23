package scoring

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/release"
)

// ErrNotFound is returned when a preset does not exist.
var ErrNotFound = errors.New("preset not found")

// Store persists presets and their ladders.
type Store struct{ DB *db.DB }

func f64(v float64) *float64 { return &v }

// Builtins are the presets every install starts with. They are ordinary rows:
// editable, clonable, and re-created only if deleted.
func Builtins() []*Preset {
	smallest := TieBreakers{Size: "smallest", CodecEfficiency: true, AudioEfficiency: true, Health: true}
	balanced := TieBreakers{Size: "none", CodecEfficiency: true, AudioEfficiency: true, Health: true}
	return []*Preset{
		{
			Name: "1080p - Smallest File", Builtin: true, MaxGBPerHour: f64(3), AudioPref: AudioOriginal, PreferredLanguage: "en",
			HardBlocks: DefaultHardBlocks(), TieBreakers: smallest,
			Ladder: []LadderStep{{1080, release.SourceWebRip}, {1080, release.SourceWebDL}, {1080, release.SourceBluRay}},
		},
		{
			Name: "1080p - Balanced", Builtin: true, MaxGBPerHour: f64(6), AudioPref: AudioOriginal, PreferredLanguage: "en",
			UpgradeEnabled: true, UpgradeCutoffTier: 3, HardBlocks: DefaultHardBlocks(), TieBreakers: balanced,
			Ladder: []LadderStep{{720, release.SourceWebDL}, {1080, release.SourceHDTV}, {1080, release.SourceWebRip}, {1080, release.SourceWebDL}, {1080, release.SourceBluRay}},
		},
		{
			Name: "2160p - Best Quality", Builtin: true, MaxGBPerHour: f64(30), AudioPref: AudioOriginal, PreferredLanguage: "en",
			UpgradeEnabled: true, UpgradeCutoffTier: 3, HardBlocks: DefaultHardBlocks(),
			TieBreakers: TieBreakers{Size: "largest", Health: true},
			Ladder:      []LadderStep{{1080, release.SourceBluRay}, {2160, release.SourceWebRip}, {2160, release.SourceWebDL}, {2160, release.SourceBluRay}, {2160, release.SourceRemux}},
		},
		{
			Name: "720p - Data Saver", Builtin: true, MaxGBPerHour: f64(1.2), AudioPref: AudioOriginal, PreferredLanguage: "en",
			HardBlocks: DefaultHardBlocks(), TieBreakers: smallest,
			Ladder: []LadderStep{{720, release.SourceHDTV}, {720, release.SourceWebRip}, {720, release.SourceWebDL}, {720, release.SourceBluRay}},
		},
		{
			Name: "Any - First Match", Builtin: true, AudioPref: AudioOriginal, PreferredLanguage: "en",
			HardBlocks: DefaultHardBlocks(), TieBreakers: TieBreakers{Size: "none", Health: true},
			Ladder: []LadderStep{{0, "any"}},
		},
	}
}

// EnsureBuiltins inserts any built-in preset that is missing by name.
func (s *Store) EnsureBuiltins(ctx context.Context) error {
	var seeded bool
	if err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM settings WHERE key = 'presets.seeded')`).Scan(&seeded); err != nil {
		return err
	}
	if seeded {
		return nil
	}
	for _, p := range Builtins() {
		var n int
		if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM presets WHERE name = ?`, p.Name).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if err := s.Save(ctx, p); err != nil {
				return err
			}
		}
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('presets.seeded', 'true') ON CONFLICT(key) DO NOTHING`)
	return err
}

const presetCols = `id, name, is_builtin, max_gb_per_hour, min_bytes, max_bytes, audio_pref, preferred_language, upgrade_enabled, upgrade_cutoff_tier, hard_blocks_json, tie_breakers_json`

func scanPreset(sc interface{ Scan(...any) error }) (*Preset, error) {
	var p Preset
	var rate sql.NullFloat64
	var minB, maxB sql.NullInt64
	var hb, tb string
	if err := sc.Scan(&p.ID, &p.Name, &p.Builtin, &rate, &minB, &maxB, &p.AudioPref, &p.PreferredLanguage, &p.UpgradeEnabled, &p.UpgradeCutoffTier, &hb, &tb); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if rate.Valid {
		p.MaxGBPerHour = &rate.Float64
	}
	if minB.Valid {
		p.MinBytes = &minB.Int64
	}
	if maxB.Valid {
		p.MaxBytes = &maxB.Int64
	}
	p.HardBlocks = DefaultHardBlocks()
	_ = json.Unmarshal([]byte(hb), &p.HardBlocks)
	_ = json.Unmarshal([]byte(tb), &p.TieBreakers)
	if p.TieBreakers.TrustedGroups == nil {
		p.TieBreakers.TrustedGroups = []string{}
	}
	if p.TieBreakers.AvoidGroups == nil {
		p.TieBreakers.AvoidGroups = []string{}
	}
	return &p, nil
}

func (s *Store) ladder(ctx context.Context, id int64) ([]LadderStep, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT resolution, source FROM preset_ladder_steps WHERE preset_id = ? ORDER BY position`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LadderStep{}
	for rows.Next() {
		var st LadderStep
		if err := rows.Scan(&st.Resolution, &st.Source); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Store) Get(ctx context.Context, id int64) (*Preset, error) {
	p, err := scanPreset(s.DB.QueryRowContext(ctx, `SELECT `+presetCols+` FROM presets WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	p.Ladder, err = s.ladder(ctx, id)
	return p, err
}

func (s *Store) List(ctx context.Context) ([]*Preset, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+presetCols+` FROM presets ORDER BY is_builtin DESC, id`)
	if err != nil {
		return nil, err
	}
	var out []*Preset
	for rows.Next() {
		p, err := scanPreset(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, p := range out {
		if p.Ladder, err = s.ladder(ctx, p.ID); err != nil {
			return nil, err
		}
	}
	if out == nil {
		out = []*Preset{}
	}
	return out, nil
}

var validSources = map[string]bool{"any": true, release.SourceDVD: true, release.SourceHDTV: true, release.SourceWebRip: true, release.SourceWebDL: true, release.SourceBluRay: true, release.SourceRemux: true, release.SourceCam: true, release.SourceTS: true, release.SourceScr: true}
var validAudio = map[string]bool{AudioOriginal: true, AudioPreferredDub: true, AudioMulti: true, AudioFallbackOriginal: true}

// Validate checks a preset before it is stored.
func (p *Preset) Validate() error {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return errors.New("a preset needs a name")
	}
	if len(p.Ladder) == 0 {
		return errors.New("a preset needs at least one quality on its ladder")
	}
	for _, st := range p.Ladder {
		if !validSources[st.Source] {
			return fmt.Errorf("unknown source %q", st.Source)
		}
		switch st.Resolution {
		case 0, 360, 480, 576, 720, 1080, 2160:
		default:
			return fmt.Errorf("unknown resolution %d", st.Resolution)
		}
	}
	if p.AudioPref == "" {
		p.AudioPref = AudioOriginal
	}
	if !validAudio[p.AudioPref] {
		return fmt.Errorf("unknown audio preference %q", p.AudioPref)
	}
	if p.MaxGBPerHour != nil && *p.MaxGBPerHour <= 0 {
		p.MaxGBPerHour = nil
	}
	if p.MinBytes != nil && p.MaxBytes != nil && *p.MaxBytes > 0 && *p.MinBytes > *p.MaxBytes {
		return errors.New("the minimum size is larger than the maximum")
	}
	if p.UpgradeCutoffTier < 0 || p.UpgradeCutoffTier >= len(p.Ladder) {
		p.UpgradeCutoffTier = len(p.Ladder) - 1
	}
	switch p.TieBreakers.Size {
	case "smallest", "largest":
	default:
		p.TieBreakers.Size = "none"
	}
	return nil
}

// Save inserts (ID 0) or updates a preset and replaces its ladder.
func (s *Store) Save(ctx context.Context, p *Preset) error {
	if err := p.Validate(); err != nil {
		return err
	}
	hb, _ := json.Marshal(p.HardBlocks)
	tb, _ := json.Marshal(p.TieBreakers)
	return s.DB.Tx(ctx, func(tx *sql.Tx) error {
		now := db.Now()
		if p.ID == 0 {
			res, err := tx.ExecContext(ctx, `INSERT INTO presets (name, is_builtin, max_gb_per_hour, min_bytes, max_bytes, audio_pref, preferred_language, upgrade_enabled, upgrade_cutoff_tier, hard_blocks_json, tie_breakers_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				p.Name, p.Builtin, p.MaxGBPerHour, p.MinBytes, p.MaxBytes, p.AudioPref, p.PreferredLanguage, p.UpgradeEnabled, p.UpgradeCutoffTier, string(hb), string(tb), now, now)
			if err != nil {
				if strings.Contains(err.Error(), "UNIQUE") {
					return errors.New("a preset with that name already exists")
				}
				return err
			}
			p.ID, _ = res.LastInsertId()
		} else {
			res, err := tx.ExecContext(ctx, `UPDATE presets SET name = ?, max_gb_per_hour = ?, min_bytes = ?, max_bytes = ?, audio_pref = ?, preferred_language = ?, upgrade_enabled = ?, upgrade_cutoff_tier = ?, hard_blocks_json = ?, tie_breakers_json = ?, updated_at = ? WHERE id = ?`,
				p.Name, p.MaxGBPerHour, p.MinBytes, p.MaxBytes, p.AudioPref, p.PreferredLanguage, p.UpgradeEnabled, p.UpgradeCutoffTier, string(hb), string(tb), now, p.ID)
			if err != nil {
				if strings.Contains(err.Error(), "UNIQUE") {
					return errors.New("a preset with that name already exists")
				}
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return ErrNotFound
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM preset_ladder_steps WHERE preset_id = ?`, p.ID); err != nil {
				return err
			}
		}
		for i, st := range p.Ladder {
			if _, err := tx.ExecContext(ctx, `INSERT INTO preset_ladder_steps (preset_id, position, resolution, source) VALUES (?, ?, ?, ?)`, p.ID, i, st.Resolution, st.Source); err != nil {
				return err
			}
		}
		return nil
	})
}

// Clone copies a preset under a new name. The copy is never a built-in.
func (s *Store) Clone(ctx context.Context, id int64, name string) (*Preset, error) {
	p, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	p.ID, p.Builtin = 0, false
	if strings.TrimSpace(name) == "" {
		name = p.Name + " (copy)"
	}
	p.Name = name
	if err := s.Save(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

// Delete removes a preset that nothing uses.
func (s *Store) Delete(ctx context.Context, id int64) error {
	var inUse int
	if err := s.DB.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM media_items WHERE preset_id = ?) + (SELECT COUNT(*) FROM import_lists WHERE preset_id = ?)`, id, id).Scan(&inUse); err != nil {
		return err
	}
	if inUse > 0 {
		return fmt.Errorf("this preset is used by %d items or lists; move them to another preset first", inUse)
	}
	res, err := s.DB.ExecContext(ctx, `DELETE FROM presets WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
