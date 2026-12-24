// Package mediainfo reads what is inside a video file with ffprobe: the
// container, the codecs, the length. The importer uses it to spot fakes and
// samples; the player uses it to decide how a browser can play the file.
package mediainfo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// ErrNoFFprobe means ffprobe is not installed where Marrow looks.
var ErrNoFFprobe = errors.New("ffprobe is not available - install ffmpeg or set MARROW_FFPROBE")

// ErrNotMedia means ffprobe could not read the file as video.
var ErrNotMedia = errors.New("this is not a playable video file")

// Video describes the main video stream.
type Video struct {
	Index    int    `json:"index"`
	Codec    string `json:"codec"` // h264, hevc, av1, vp9, mpeg2video, mpeg4, vc1...
	Profile  string `json:"profile"`
	Level    int    `json:"level"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	BitDepth int    `json:"bit_depth"`
	HDR      string `json:"hdr"` // "", hdr10, hlg, dv
}

// Audio describes one audio stream.
type Audio struct {
	Index    int    `json:"index"`
	Codec    string `json:"codec"`
	Profile  string `json:"profile"`
	Language string `json:"language"`
	Title    string `json:"title"`
	Channels int    `json:"channels"`
	Default  bool   `json:"default"`
}

// Info is the result of a probe.
type Info struct {
	Container string  `json:"container"` // matroska, mp4, webm, avi, mpegts...
	Duration  float64 `json:"duration"`  // seconds
	Video     *Video  `json:"video"`
	Audio     []Audio `json:"audio"`
	Subtitles int     `json:"subtitles"`
}

type probeDoc struct {
	Format struct {
		Name     string `json:"format_name"`
		Duration string `json:"duration"`
	} `json:"format"`
	Streams []struct {
		Index         int               `json:"index"`
		Type          string            `json:"codec_type"`
		Codec         string            `json:"codec_name"`
		Profile       string            `json:"profile"`
		Level         int               `json:"level"`
		Width         int               `json:"width"`
		Height        int               `json:"height"`
		PixFmt        string            `json:"pix_fmt"`
		BitsRaw       string            `json:"bits_per_raw_sample"`
		ColorTransfer string            `json:"color_transfer"`
		Channels      int               `json:"channels"`
		Duration      string            `json:"duration"`
		Tags          map[string]string `json:"tags"`
		Disposition   map[string]int    `json:"disposition"`
		SideData      []struct {
			Type string `json:"side_data_type"`
		} `json:"side_data_list"`
	} `json:"streams"`
}

// Probe reads a file (a path or a URL ffprobe can open). opts are extra
// ffprobe options for how to open it.
func Probe(ctx context.Context, ffprobe, src string, opts ...string) (*Info, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	args := append([]string{"-v", "error", "-print_format", "json", "-show_format", "-show_streams"}, opts...)
	cmd := exec.CommandContext(ctx, ffprobe, append(args, src)...)
	cmd.Env = Env()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		// A bare name that is not on the PATH, or a configured path that
		// does not exist.
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNoFFprobe
		}
		var pathErr *exec.Error
		if errors.As(err, &pathErr) {
			return nil, ErrNoFFprobe
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("ffprobe took too long to read the file")
		}
		return nil, fmt.Errorf("%w (%s)", ErrNotMedia, firstLine(stderr.String()))
	}
	return parse(out)
}

// Env is the environment for ffmpeg and ffprobe. The only addresses they are
// given are this server's own, which a system-wide proxy could not reach.
func Env() []string { return append(os.Environ(), "no_proxy=*") }

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return "ffprobe could not read it"
	}
	return s
}

func parse(raw []byte) (*Info, error) {
	var doc probeDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("could not read ffprobe's output: %w", err)
	}
	info := &Info{Container: container(doc.Format.Name)}
	info.Duration, _ = strconv.ParseFloat(doc.Format.Duration, 64)
	for _, st := range doc.Streams {
		tags := map[string]string{}
		for k, v := range st.Tags {
			tags[strings.ToLower(k)] = v
		}
		switch st.Type {
		case "video":
			// Cover art is a "video" stream too.
			if st.Disposition["attached_pic"] == 1 || st.Codec == "mjpeg" || st.Codec == "png" || info.Video != nil {
				continue
			}
			v := &Video{Index: st.Index, Codec: st.Codec, Profile: st.Profile, Level: st.Level, Width: st.Width, Height: st.Height, BitDepth: 8}
			if n, err := strconv.Atoi(st.BitsRaw); err == nil && n > 0 {
				v.BitDepth = n
			} else if strings.Contains(st.PixFmt, "p10") {
				v.BitDepth = 10
			} else if strings.Contains(st.PixFmt, "p12") {
				v.BitDepth = 12
			}
			switch st.ColorTransfer {
			case "smpte2084":
				v.HDR = "hdr10"
			case "arib-std-b67":
				v.HDR = "hlg"
			}
			for _, sd := range st.SideData {
				if strings.Contains(sd.Type, "DOVI") || strings.Contains(sd.Type, "Dolby Vision") {
					v.HDR = "dv"
				}
			}
			info.Video = v
			if info.Duration == 0 {
				info.Duration, _ = strconv.ParseFloat(st.Duration, 64)
			}
		case "audio":
			info.Audio = append(info.Audio, Audio{Index: st.Index, Codec: st.Codec, Profile: st.Profile, Language: tags["language"], Title: tags["title"], Channels: st.Channels, Default: st.Disposition["default"] == 1})
		case "subtitle":
			info.Subtitles++
		}
	}
	if info.Video == nil {
		return nil, fmt.Errorf("%w (it has no video stream)", ErrNotMedia)
	}
	return info, nil
}

func container(name string) string {
	switch {
	case strings.Contains(name, "webm") && !strings.Contains(name, "matroska"):
		return "webm"
	case strings.Contains(name, "matroska"):
		// ffprobe reports "matroska,webm" for both.
		return "matroska"
	case strings.Contains(name, "mp4") || strings.Contains(name, "mov"):
		return "mp4"
	case strings.Contains(name, "mpegts"):
		return "mpegts"
	}
	if i := strings.IndexByte(name, ','); i >= 0 {
		return name[:i]
	}
	return name
}

// Resolution buckets the picture size the way release names do. Width is
// checked too, because a 2.39:1 film at "1080p" is only 800 lines tall.
func (v *Video) Resolution() int {
	switch w, h := v.Width, v.Height; {
	case w >= 3800 || h >= 2000:
		return 2160
	case w >= 2500 || h >= 1400:
		return 1440
	case w >= 1900 || h >= 1000:
		return 1080
	case w >= 1260 || h >= 700:
		return 720
	case h >= 560:
		return 576
	case h >= 400 || w >= 700:
		return 480
	}
	return 360
}

// ShortCodec is the codec name as release titles and Marrow's presets use it.
func (v *Video) ShortCodec() string {
	switch v.Codec {
	case "mpeg2video":
		return "mpeg2"
	case "mpeg4", "msmpeg4v3":
		return "xvid"
	}
	return v.Codec
}

// ShortCodec maps ffprobe's audio codec names onto Marrow's.
func (a Audio) ShortCodec() string {
	switch {
	case a.Codec == "dts" && (strings.Contains(a.Profile, "MA") || strings.Contains(a.Profile, "HRA") || strings.Contains(a.Profile, "X")):
		return "dtshd"
	case strings.HasPrefix(a.Codec, "pcm_"):
		return "pcm"
	}
	return a.Codec
}

// MIME returns the codec string a browser understands for the video stream
// (RFC 6381), or "" when no browser plays it.
func (v *Video) MIME() string {
	switch v.Codec {
	case "h264":
		prof := map[string]string{"Constrained Baseline": "42E0", "Baseline": "4200", "Main": "4D40", "Extended": "5800", "High": "6400", "High 10": "6E00", "High 4:2:2": "7A00", "High 4:4:4 Predictive": "F400"}[v.Profile]
		if prof == "" {
			prof = "6400"
		}
		level := v.Level
		if level <= 0 {
			level = 41
		}
		return fmt.Sprintf("avc1.%s%02X", prof, level)
	case "hevc":
		level := v.Level
		if level <= 0 {
			level = 120
		}
		if v.BitDepth >= 10 {
			return fmt.Sprintf("hvc1.2.4.L%d.B0", level)
		}
		return fmt.Sprintf("hvc1.1.6.L%d.B0", level)
	case "av1":
		level := v.Level
		if level < 0 {
			level = 8
		}
		return fmt.Sprintf("av01.0.%02dM.%02d", level, max(v.BitDepth, 8))
	case "vp9":
		if v.BitDepth >= 10 {
			return "vp09.02.40.10"
		}
		return "vp09.00.40.08"
	case "vp8":
		return "vp8"
	}
	return ""
}

// MIME returns the browser codec string for an audio stream, or "".
func (a Audio) MIME() string {
	switch a.Codec {
	case "aac":
		if strings.Contains(a.Profile, "HE") {
			return "mp4a.40.5"
		}
		return "mp4a.40.2"
	case "mp3":
		return "mp4a.40.34"
	case "ac3":
		return "ac-3"
	case "eac3":
		return "ec-3"
	case "opus":
		return "opus"
	case "flac":
		return "flac"
	case "vorbis":
		return "vorbis"
	}
	return ""
}

// Languages lists the distinct audio languages, in stream order.
func (i *Info) Languages() []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range i.Audio {
		l := strings.ToLower(a.Language)
		if l == "" || l == "und" || seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, l)
	}
	return out
}
