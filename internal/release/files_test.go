package release

import "testing"

func TestFakeProgram(t *testing.T) {
	const mb = 1 << 20
	for name, c := range map[string]struct {
		files []FileInfo
		want  string
	}{
		"nothing known yet":        {nil, ""},
		"a plain film":             {[]FileInfo{{"Film/Film.mkv", 2000 * mb}, {"Film/Film.srt", 1}}, ""},
		"litter beside a film":     {[]FileInfo{{"Film/Film.mkv", 2000 * mb}, {"Film/RARBG.exe", 100}}, ""},
		"litter beside archives":   {[]FileInfo{{"Film/film.rar", 50 * mb}, {"Film/setup.exe", 100}}, ""},
		"only a program":           {[]FileInfo{{"Film/Film.mkv.EXE", 3 * mb}, {"Film/readme.txt", 1}}, "Film.mkv.EXE"},
		"a program and a decoy":    {[]FileInfo{{"Film/readme/readme.mkv", 1427 * mb}, {"Film/Film.exe", 847 * mb}}, "Film.exe"},
		"backslashes in the name":  {[]FileInfo{{`Film\Film.scr`, mb}}, "Film.scr"},
		"no video, but no program": {[]FileInfo{{"Film/Film.iso", 4000 * mb}}, ""},
	} {
		if got := FakeProgram(c.files); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}
