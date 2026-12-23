package subtitles

import (
	"context"
	"errors"
	"path"
	"strings"

	"github.com/usersaynoso/marrow/internal/db"
)

var languageNames = map[string]string{
	"english": "en", "french": "fr", "german": "de", "spanish": "es", "italian": "it", "portuguese": "pt", "dutch": "nl", "polish": "pl", "russian": "ru",
	"japanese": "ja", "korean": "ko", "chinese": "zh", "swedish": "sv", "danish": "da", "norwegian": "no", "finnish": "fi", "turkish": "tr", "czech": "cs",
	"hungarian": "hu", "greek": "el", "hebrew": "he", "arabic": "ar", "ukrainian": "uk", "romanian": "ro", "hindi": "hi",
}

// SidecarInfo reads the language and flags out of a subtitle file's name,
// e.g. "Film (2020).en.forced.srt" or "2_English.srt". videoStem is the video
// file's name without its extension.
func SidecarInfo(videoStem, name string) (lang string, forced, sdh bool) {
	base := strings.TrimSuffix(name, path.Ext(name))
	base = strings.TrimPrefix(base, videoStem)
	lang = "und"
	for _, tok := range strings.FieldsFunc(strings.ToLower(base), func(r rune) bool {
		return r == '.' || r == '_' || r == '-' || r == ' ' || r == '[' || r == ']' || r == '(' || r == ')'
	}) {
		switch tok {
		case "forced", "foreign":
			forced = true
		case "sdh", "hi", "cc":
			// "hi" is also Hindi's code, but as a subtitle tag it is far more
			// often "hearing impaired".
			sdh = true
		default:
			if l, ok := languageNames[tok]; ok {
				lang = l
			} else if l := NormaliseLanguage(tok); l != "und" && (len(tok) == 3 || len(tok) == 2 && lang == "und") {
				if _, known := lang3to2[tok]; known || len(tok) == 2 && isLanguageCode(tok) {
					lang = l
				}
			}
		}
	}
	return lang, forced, sdh
}

func isLanguageCode(two string) bool {
	for _, v := range lang3to2 {
		if v == two {
			return true
		}
	}
	return false
}

// ImportSidecar stores a subtitle file that came with a download beside the
// library file, as SRT. Files Marrow cannot read as text subtitles are
// refused.
func (s *Service) ImportSidecar(ctx context.Context, mediaFileID int64, videoStem, name string, data []byte) error {
	if s.Files == nil {
		return errors.New("storage is not ready")
	}
	cues, err := Parse(data)
	if err != nil {
		return err
	}
	lang, forced, sdh := SidecarInfo(videoStem, name)
	suffix := lang
	if forced {
		suffix += ".forced"
	}
	if sdh {
		suffix += ".sdh"
	}
	var exists bool
	_ = s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM subtitle_tracks WHERE media_file_id = ? AND origin = 'sidecar' AND language = ? AND forced = ? AND sdh = ?)`, mediaFileID, lang, forced, sdh).Scan(&exists)
	if exists {
		return nil
	}
	key, err := s.Files.WriteSidecar(ctx, mediaFileID, suffix+".srt", SRT(cues))
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO subtitle_tracks (media_file_id, language, format, forced, sdh, origin, storage_key, created_at) VALUES (?, ?, 'srt', ?, ?, 'sidecar', ?, ?)`,
		mediaFileID, lang, forced, sdh, key, db.Now())
	return err
}
