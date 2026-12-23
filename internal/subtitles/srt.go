// Package subtitles finds, extracts and adjusts subtitles: embedded streams
// via ffmpeg, downloads from providers such as OpenSubtitles.com, and timing
// offsets.
package subtitles

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// WebVTT may leave the hours off its timestamps; SRT never does.

// Cue is one subtitle line with its timing in milliseconds.
type Cue struct {
	Start, End int64
	Text       string
}

var reTiming = regexp.MustCompile(`(?:(\d{1,3}):)?(\d{2}):(\d{2})[,.](\d{1,3})\s*-->\s*(?:(\d{1,3}):)?(\d{2}):(\d{2})[,.](\d{1,3})`)

// ToUTF8 decodes subtitle bytes: BOM-marked UTF-8/UTF-16, valid UTF-8, or
// else Windows-1252, which is what most old SRT files are.
func ToUTF8(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		return string(b[3:])
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}), bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		if out, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder().Bytes(b); err == nil {
			return string(out)
		}
	}
	if utf8.Valid(b) {
		return string(b)
	}
	if out, err := charmap.Windows1252.NewDecoder().Bytes(b); err == nil {
		return string(out)
	}
	return strings.ToValidUTF8(string(b), "")
}

func ms(h, m, s, frac string) int64 {
	hh, _ := strconv.ParseInt(h, 10, 64)
	mm, _ := strconv.ParseInt(m, 10, 64)
	ss, _ := strconv.ParseInt(s, 10, 64)
	for len(frac) < 3 {
		frac += "0"
	}
	ff, _ := strconv.ParseInt(frac, 10, 64)
	return ((hh*60+mm)*60+ss)*1000 + ff
}

// Parse reads SRT or WebVTT into cues. Anything without a timing line is
// rejected: that is how HTML error pages and archives are caught.
func Parse(data []byte) ([]Cue, error) {
	text := strings.ReplaceAll(ToUTF8(data), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	var cues []Cue
	for _, block := range strings.Split(text, "\n\n") {
		lines := strings.Split(strings.Trim(block, "\n"), "\n")
		for i, line := range lines {
			m := reTiming.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			body := strings.TrimSpace(strings.Join(lines[i+1:], "\n"))
			if body != "" {
				cues = append(cues, Cue{Start: ms(m[1], m[2], m[3], m[4]), End: ms(m[5], m[6], m[7], m[8]), Text: body})
			}
			break
		}
	}
	if len(cues) == 0 {
		return nil, errors.New("that is not a subtitle file Marrow can read")
	}
	return cues, nil
}

func stamp(t int64, sep string) string {
	if t < 0 {
		t = 0
	}
	return fmt.Sprintf("%02d:%02d:%02d%s%03d", t/3600000, t/60000%60, t/1000%60, sep, t%1000)
}

// Shift moves every cue by offset milliseconds. Cues pushed wholly before
// zero are dropped.
func Shift(cues []Cue, offset int64) []Cue {
	if offset == 0 {
		return cues
	}
	out := make([]Cue, 0, len(cues))
	for _, c := range cues {
		c.Start += offset
		c.End += offset
		if c.End <= 0 {
			continue
		}
		if c.Start < 0 {
			c.Start = 0
		}
		out = append(out, c)
	}
	return out
}

// SRT renders cues as SubRip.
func SRT(cues []Cue) []byte {
	var b bytes.Buffer
	for i, c := range cues {
		fmt.Fprintf(&b, "%d\n%s --> %s\n%s\n\n", i+1, stamp(c.Start, ","), stamp(c.End, ","), c.Text)
	}
	return b.Bytes()
}

var reSSATag = regexp.MustCompile(`\{\\[^}]*\}`)

// VTT renders cues as WebVTT, which is what browsers play.
func VTT(cues []Cue) []byte {
	var b bytes.Buffer
	b.WriteString("WEBVTT\n\n")
	for _, c := range cues {
		text := reSSATag.ReplaceAllString(c.Text, "")
		// "-->" inside a cue would end it early.
		text = strings.ReplaceAll(text, "-->", "->")
		fmt.Fprintf(&b, "%s --> %s\n%s\n\n", stamp(c.Start, "."), stamp(c.End, "."), text)
	}
	return b.Bytes()
}

// Convert parses any supported subtitle and renders it as WebVTT with an
// offset applied.
func Convert(data []byte, offsetMS int64) ([]byte, error) {
	cues, err := Parse(data)
	if err != nil {
		return nil, err
	}
	return VTT(Shift(cues, offsetMS)), nil
}
