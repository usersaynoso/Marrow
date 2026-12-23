package watch

import (
	"bytes"
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/download"
)

const mb = 1 << 20

func write(t *testing.T, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// ---- form 1: RAR volumes being unpacked as they arrive

func TestAGrowingUnpackedFileIsAvailableUpToItsLength(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "_unpack", "Film.2024.mkv")
	write(t, p, bytes.Repeat([]byte("x"), 100))
	fu := &fakeUsenet{job: &download.UsenetJob{ID: 7, Queued: true, DestDir: d, Status: "DOWNLOADING", Size: 2 * mb, Left: 1 * mb}}
	r := newRig(t, "usenet", fu)
	st := r.state()
	wantRanges(t, st.ranges, Range{0, 100})
	if st.complete || st.sizeKnown || !st.growing || st.tailFirst || st.name != "Film.2024.mkv" {
		t.Fatalf("state: %+v", st)
	}
	// The size is still a guess, so the reply says so.
	srv := r.server()
	got := get(t, srv.URL, "bytes=90-200")
	if got.code != 206 || len(got.body) != 10 || got.header.Get("Content-Range") != "bytes 90-99/*" {
		t.Fatalf("got %d, %d bytes, %q", got.code, len(got.body), got.header.Get("Content-Range"))
	}
	if h := got.header; h.Get("X-Marrow-Watch-Growing") != "1" || h.Get("X-Marrow-Watch-Size-Known") != "0" || h.Get("X-Marrow-Watch-Ranges") != "0-100" {
		t.Fatalf("headers: %v", h)
	}
	if s := r.status(); len(s.Ranges) != 1 || s.Ranges[0] != [2]int64{0, 100} || s.Progress != 0.5 {
		t.Fatalf("status: %+v", s)
	}
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.Write(bytes.Repeat([]byte("y"), 50))
	f.Close()
	if st := r.state(); st.contiguous() != 150 {
		t.Fatalf("after it grew: %+v", st.ranges)
	}
	// Moved to the history as a success: whole, and its size is now known.
	fu.set(func() { fu.job = &download.UsenetJob{ID: 7, Status: "SUCCESS/ALL", FinalDir: d} })
	st = r.state()
	if !st.complete || !st.sizeKnown || st.size != 150 {
		t.Fatalf("after it finished: %+v", st)
	}
	if got := get(t, srv.URL, "bytes=150-"); got.code != 416 {
		t.Fatalf("past the end of the finished file: %d", got.code)
	}
}

func TestAnNZBGetJobThatDidNotSucceedIsNeverCalledComplete(t *testing.T) {
	for name, after := range map[string]*download.UsenetJob{
		"gone from queue and history": nil,
		"deleted by hand":             {ID: 7, Status: "DELETED/MANUAL"},
		"failed to unpack":            {ID: 7, Status: "FAILURE/UNPACK"},
	} {
		d := t.TempDir()
		write(t, filepath.Join(d, "_unpack", "Film.2024.mkv"), bytes.Repeat([]byte("x"), 100))
		fu := &fakeUsenet{job: &download.UsenetJob{ID: 7, Queued: true, DestDir: d, Status: "DOWNLOADING", Size: 2 * mb, Left: 1 * mb}}
		r := newRig(t, "usenet", fu)
		srv := r.server()
		if got := get(t, srv.URL, "bytes=0-9"); got.code != 206 {
			t.Fatalf("%s: before: %d", name, got.code)
		}
		fu.set(func() { fu.job = after })
		if got := get(t, srv.URL, "bytes=0-9"); got.code != 404 {
			t.Fatalf("%s: a read got %d, want 404", name, got.code)
		}
		if _, err := r.svc.Status(context.Background(), 5, -1, -1); !isCode(err, 404) {
			t.Fatalf("%s: status: %v", name, err)
		}
	}
}

func TestAnUnpackThatStartedAgainIsNotServedFromTheAbandonedFile(t *testing.T) {
	// DirectUnpack fails part way; NZBGet unpacks again from scratch. The
	// file held open is a dead end, shorter than the real one.
	d, final := t.TempDir(), t.TempDir()
	p := filepath.Join(d, "_unpack", "Film.2024.mkv")
	write(t, p, []byte("only the first part"))
	fu := &fakeUsenet{job: &download.UsenetJob{ID: 7, Queued: true, DestDir: d, Status: "DOWNLOADING", Size: mb}}
	r := newRig(t, "usenet", fu)
	r.state()
	os.Remove(p)
	write(t, filepath.Join(final, "Film.2024.mkv"), []byte("the whole film, start to finish"))
	fu.set(func() { fu.job = &download.UsenetJob{ID: 7, Status: "SUCCESS/ALL", FinalDir: final} })
	got := get(t, r.server().URL, "")
	if got.code != 206 || string(got.body) != "the whole film, start to finish" {
		t.Fatalf("got %d %q", got.code, got.body)
	}
}

func TestAFolderNZBGetHasNotSharedIsNamed(t *testing.T) {
	fu := &fakeUsenet{job: &download.UsenetJob{ID: 7, Queued: true, DestDir: "/intermediate/Film.2024.#7", Status: "DOWNLOADING", Size: mb}}
	r := newRig(t, "usenet", fu)
	s := r.status()
	if s.Ready || s.Streamable || !strings.Contains(s.Reason, "/intermediate/Film.2024.#7") || !strings.Contains(s.Reason, "NZBGet") {
		t.Fatalf("status: %+v", s)
	}
	// The folder above is there, the job's own not yet: just not started.
	d := t.TempDir()
	fu.set(func() { fu.job.DestDir = filepath.Join(d, "Film.2024.#7") })
	if s := r.status(); !s.Streamable || !strings.Contains(s.Reason, "not started writing") {
		t.Fatalf("status: %+v", s)
	}
	// A path mapping brings it into view.
	write(t, filepath.Join(d, "Film.2024.#7", "_unpack", "Film.2024.mkv"), []byte("mapped"))
	fu.set(func() { fu.job.DestDir = "/intermediate/Film.2024.#7" })
	r.client.Mappings = [][2]string{{"/intermediate", d}}
	if got := get(t, r.server().URL, ""); string(got.body) != "mapped" {
		t.Fatalf("with a mapping: %d %q", got.code, got.body)
	}
}

func TestALooseVideoWithoutDirectWriteWaitsUntilFinished(t *testing.T) {
	d := t.TempDir()
	write(t, filepath.Join(d, "Film.2024.mkv"), []byte("x"))
	fu := &fakeUsenet{job: &download.UsenetJob{ID: 7, Queued: true, DestDir: d, Status: "DOWNLOADING", Size: mb,
		Files: []download.UsenetFile{{ID: 3, Name: "Film.2024.vol00+1.par2", Size: 10, Remaining: 10}}}}
	r := newRig(t, "usenet", fu)
	if s := r.status(); s.Streamable || !strings.Contains(s.Reason, "not packed in RAR") {
		t.Fatalf("status: %+v", s)
	}
}

// ---- form 3: no RAR, written in place

// inPlace sets up a 12 MiB film NZBGet is writing straight into place:
// the first 4 MiB and 3 MiB from 6 MiB on have arrived.
func inPlace(t *testing.T) (dir, p string, fu *fakeUsenet) {
	t.Helper()
	dir = t.TempDir()
	p = filepath.Join(dir, "412.out.tmp")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	f.Truncate(12 * mb)
	f.WriteAt(bytes.Repeat([]byte("a"), 4*mb), 0)
	f.WriteAt(bytes.Repeat([]byte("b"), 3*mb), 6*mb)
	f.Close()
	// NZBGet counts encoded bytes: 13 for every 12 of the file's own.
	fu = &fakeUsenet{job: &download.UsenetJob{ID: 8, Queued: true, DestDir: dir, Status: "DOWNLOADING", Size: 15 * mb, Left: 7 * mb, Files: []download.UsenetFile{
		{ID: 412, Name: "Film.2026.mkv", Size: 13 * mb, Remaining: 13*mb - 7*mb*13/12},
		{ID: 405, Name: "Film.2026.vol-01.par2", Size: 2 * mb, Remaining: 2 * mb, Paused: true},
	}}}
	return dir, p, fu
}

func holes(block int64, runs ...Range) func(*os.File, int64) ([]Range, int64, error) {
	return func(*os.File, int64) ([]Range, int64, error) { return runs, block, nil }
}

func TestAFileWrittenInPlaceServesOnlyItsWrittenRuns(t *testing.T) {
	for _, real := range []bool{false, true} {
		d, p, fu := inPlace(t)
		r := newRig(t, "usenet", fu)
		if real {
			// The filesystem's own map. Linux keeps these holes; macOS
			// does not, and there it must be refused.
			chk, _ := os.Open(p)
			runs, _, err := dataRuns(chk, 12*mb)
			chk.Close()
			if err != nil || len(runs) != 2 || runs[0] != (Range{0, 4 * mb}) || runs[1] != (Range{6 * mb, 9 * mb}) {
				if st := r.state(); st.streamable || len(st.ranges) != 0 {
					t.Fatalf("no usable hole map here (%v, %v), yet it is being served: %+v", runs, err, st)
				}
				t.Logf("this filesystem does not report the holes (%v, %v); it is refused, as it should be", runs, err)
				continue
			}
			t.Log("checked against this filesystem's own hole map")
		} else {
			r.svc.holeMap = holes(4096, Range{0, 4 * mb}, Range{6 * mb, 9 * mb})
		}
		st := r.state()
		if st.name != "Film.2026.mkv" || !st.sizeKnown || st.size != 12*mb || st.complete || !st.growing {
			t.Fatalf("state: %+v", st)
		}
		// The edges inside the file are held back by a mebibyte; the start is not.
		wantRanges(t, st.ranges, Range{0, 3 * mb}, Range{7 * mb, 8 * mb})
		srv := r.server()
		r.svc.Wait = 20_000_000
		if got := get(t, srv.URL, rangeOf(3*mb-4, 5*mb)); got.code != 206 || string(got.body) != "aaaa" {
			t.Fatalf("up to the held-back edge: %d %q", got.code, got.body)
		}
		if got := get(t, srv.URL, rangeOf(5*mb, 5*mb+10)); got.code != 503 {
			t.Fatalf("inside the hole: %d", got.code)
		}
		if got := get(t, srv.URL, rangeOf(7*mb, 7*mb+3)); got.code != 206 || string(got.body) != "bbb" || got.header.Get("X-Marrow-Watch-Ranges") != fmt.Sprintf("0-%d,%d-%d", 3*mb, 7*mb, 8*mb) {
			t.Fatalf("the second run: %d %q %q", got.code, got.body, got.header.Get("X-Marrow-Watch-Ranges"))
		}
		// NZBGet finishes the file and gives it its name: whole.
		os.Rename(p, filepath.Join(d, "Film.2026.mkv"))
		fu.set(func() { fu.job.Files = fu.job.Files[1:] })
		st = r.state()
		if !st.complete {
			t.Fatal("not complete after NZBGet finished the file")
		}
		wantRanges(t, st.ranges, Range{0, 12 * mb})
	}
}

func TestAHoleMapThatCannotBeBelievedIsNeverUsed(t *testing.T) {
	for name, fake := range map[string]func(*os.File, int64) ([]Range, int64, error){
		// Every byte "is data", yet NZBGet has more to fetch: this
		// filesystem keeps no holes, and the rest is zeros.
		"no holes at all": holes(4096, Range{0, 12 * mb}),
		// Far more data than NZBGet has downloaded.
		"more than was downloaded": holes(4096, Range{0, 11 * mb}),
		// Blocks so big a missing article could hide inside its neighbours'.
		"very large blocks":     holes(1<<20, Range{0, 4 * mb}, Range{6 * mb, 9 * mb}),
		"runs outside the file": holes(4096, Range{0, 4 * mb}, Range{6 * mb, 90 * mb}),
		"no answer": func(*os.File, int64) ([]Range, int64, error) {
			return nil, 0, os.ErrInvalid
		},
	} {
		_, _, fu := inPlace(t)
		r := newRig(t, "usenet", fu)
		r.svc.holeMap = fake
		s := r.status()
		if s.Ready || s.Streamable || s.Contiguous != 0 || s.Downloaded != 0 || !strings.Contains(s.Reason, "cannot tell which parts") {
			t.Fatalf("%s: status: %+v", name, s)
		}
		srv := r.server()
		r.svc.Wait = 20_000_000
		if got := get(t, srv.URL, "bytes=0-9"); got.code != 503 {
			t.Fatalf("%s: a read got %d", name, got.code)
		}
	}
}

func TestNoHolesNearTheEndIsStillRefused(t *testing.T) {
	// All but the last article has arrived, and the filesystem says the
	// whole file is data. The sums nearly agree, but with something still
	// to fetch and no hole to show for it, the map cannot be believed.
	_, _, fu := inPlace(t)
	fu.job.Files[0].Remaining = 600 << 10
	r := newRig(t, "usenet", fu)
	r.svc.holeMap = holes(4096, Range{0, 12 * mb})
	if s := r.status(); s.Ready || s.Streamable || s.Downloaded != 0 {
		t.Fatalf("status: %+v", s)
	}
}

func TestARandomlyNamedFileIsFoundByItsFirstBytes(t *testing.T) {
	d := t.TempDir()
	f, _ := os.Create(filepath.Join(d, "433.out.tmp"))
	f.Truncate(8 * mb)
	f.WriteAt(append([]byte("\x1a\x45\xdf\xa3"), bytes.Repeat([]byte("m"), 3*mb)...), 0)
	f.Close()
	fu := &fakeUsenet{job: &download.UsenetJob{ID: 13, Name: "About.Schmidt.2002", Queued: true, DestDir: d, Status: "DOWNLOADING", Size: 9 * mb, Left: 5 * mb, Files: []download.UsenetFile{
		{ID: 433, Name: "Qp5YpLtXjleEgxF611U", Size: 9 * mb, Remaining: 5 * mb},
		{ID: 441, Name: "3BEpYQPtBqg.par2", Size: 20 * mb, Remaining: 20 * mb, Paused: true},
	}}}
	r := newRig(t, "usenet", fu)
	r.svc.holeMap = holes(4096, Range{0, 3*mb + 4096})
	st := r.state()
	if st.name != "About.Schmidt.2002.mkv" {
		t.Fatalf("name %q", st.name)
	}
	if len(st.ranges) == 0 || st.ranges[0].Start != 0 || !r.status().Ready {
		t.Fatalf("state: %+v", st)
	}
}

func TestFileNamesFromAnNZBCannotLeadOutOfTheJob(t *testing.T) {
	outside := t.TempDir()
	write(t, filepath.Join(outside, "secret.mkv"), []byte("\x1a\x45\xdf\xa3 private"))
	d := t.TempDir()
	rel, _ := filepath.Rel(d, filepath.Join(outside, "secret.mkv"))
	os.Symlink(filepath.Join(outside, "secret.mkv"), filepath.Join(d, "link.mkv"))
	os.Symlink(outside, filepath.Join(d, "_unpack"))
	for _, name := range []string{filepath.ToSlash(rel), filepath.Join(outside, "secret.mkv"), "link.mkv"} {
		fu := &fakeUsenet{job: &download.UsenetJob{ID: 8, Queued: true, DestDir: d, Status: "DOWNLOADING", Size: mb, Files: []download.UsenetFile{
			{ID: 1, Name: name, Size: 100, Remaining: 0}}}}
		r := newRig(t, "usenet", fu)
		r.svc.holeMap = holes(4096, Range{0, 12})
		srv := r.server()
		r.svc.Wait = 20_000_000
		if got := get(t, srv.URL, ""); got.code == 206 {
			t.Fatalf("%q was served: %q", name, got.body)
		}
	}
}

// ---- form 2: stored RAR volumes

// rar5Volume makes a minimal stored RAR5 volume holding one slice of name.
func rar5Volume(name string, data []byte, unpacked int, before, after bool) []byte {
	return rar5VolumeWith(name, data, unpacked, before, after, 0)
}

// rar5VolumeWith also sets the compression method: 0 is stored.
func rar5VolumeWith(name string, data []byte, unpacked int, before, after bool, method int) []byte {
	vi := func(v int) []byte {
		var out []byte
		for {
			b := byte(v & 0x7f)
			v >>= 7
			if v != 0 {
				out = append(out, b|0x80)
			} else {
				return append(out, b)
			}
		}
	}
	cat := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	main := cat(vi(1), vi(0), vi(1)) // type: main; no flags; archive flags: a volume
	main = cat([]byte{0, 0, 0, 0}, vi(len(main)), main)
	flags := 2
	if before {
		flags |= 8
	}
	if after {
		flags |= 16
	}
	body := cat(vi(2), vi(flags), vi(len(data)), vi(0), vi(unpacked), vi(0), vi(method<<7), vi(0), vi(len(name)), []byte(name))
	return cat(rar5Signature, main, []byte{0, 0, 0, 0}, vi(len(body)), body, data, []byte("\x00\x00\x00\x00\x03\x05\x00\x00END-OF-VOLUME"))
}

// mp4 builds an MP4 with its index after its media.
func mp4(mediaBytes int) []byte {
	mdat := append([]byte{0, 0, 0, 0, 'm', 'd', 'a', 't'}, bytes.Repeat([]byte("v"), mediaBytes)...)
	n := len(mdat)
	mdat[0], mdat[1], mdat[2], mdat[3] = byte(n>>24), byte(n>>16), byte(n>>8), byte(n)
	return bytes.Join([][]byte{[]byte("\x00\x00\x00\x10ftypisom\x00\x00\x00\x00"), mdat, []byte("\x00\x00\x00\x0cmoovINDX")}, nil)
}

// volumes lays a film out as four stored volumes, the third of them still
// downloading, with only the first volume's worth unpacked so far, and the
// "_unpack" folder in the final folder as NZBGet does when InterDir is set.
func volumes(t *testing.T, film []byte, name string) (inter, final string, fu *fakeUsenet) {
	t.Helper()
	inter = t.TempDir()
	final = filepath.Join(t.TempDir(), "movies", "Film.2003")
	cut := []int{0, 100, 200, 300, len(film)}
	for k := range 4 {
		data := rar5Volume(name, film[cut[k]:cut[k+1]], len(film), k > 0, k < 3)
		fname := fmt.Sprintf("abc.part%02d.rar", k+1)
		if k == 2 {
			fname = "77.out.tmp" // volume 3 is still downloading
		}
		write(t, filepath.Join(inter, fname), data)
	}
	write(t, filepath.Join(final, "_unpack", name), film[:100])
	fu = &fakeUsenet{job: &download.UsenetJob{ID: 14, Name: "Film.2003", Queued: true, DestDir: inter, FinalDir: final, Status: "DOWNLOADING", Size: mb,
		Files: []download.UsenetFile{{ID: 77, Name: "abc.part03.rar", Size: 150, Remaining: 50}}}}
	return inter, final, fu
}

func TestTheEndOfAnMP4IsServedFromItsLastVolume(t *testing.T) {
	film := mp4(290)
	_, _, fu := volumes(t, film, "abc.mp4")
	r := newRig(t, "usenet", fu)
	st := r.state()
	if st.name != "abc.mp4" || !st.sizeKnown || st.size != int64(len(film)) {
		t.Fatalf("state: %+v", st)
	}
	// Volumes 1 and 2 (the first also unpacked) and 4; volume 3 is not here.
	wantRanges(t, st.ranges, Range{0, 200}, Range{300, int64(len(film))})
	if !r.status().Ready {
		t.Fatalf("its index has arrived, so it should be ready: %+v", r.status())
	}
	srv := r.server()
	// Past the unpacked part, from volume 2; and the very end, from volume 4.
	if got := get(t, srv.URL, "bytes=150-159"); got.code != 206 || !bytes.Equal(got.body, film[150:160]) {
		t.Fatalf("from volume 2: %d %q", got.code, got.body)
	}
	if got := get(t, srv.URL, rangeOf(int64(len(film)-8), int64(len(film)))); !bytes.Equal(got.body, film[len(film)-8:]) {
		t.Fatalf("the end: %d %q", got.code, got.body)
	}
	// A read across the join of the unpacked file and volume 2 stops at
	// the join and carries on from there; one into volume 3 stops at 200.
	var all []byte
	for len(all) < 200 {
		got := get(t, srv.URL, rangeOf(int64(len(all)), 260))
		if got.code != 206 || len(got.body) == 0 {
			t.Fatalf("at %d: %d", len(all), got.code)
		}
		all = append(all, got.body...)
	}
	if !bytes.Equal(all, film[:200]) {
		t.Fatal("the first 200 bytes, read across the join, are not the film's")
	}
	if h := get(t, srv.URL, "bytes=0-0").header.Get("X-Marrow-Watch-Ranges"); h != fmt.Sprintf("0-200,300-%d", len(film)) {
		t.Fatalf("ranges header %q", h)
	}
}

func TestAnMP4WaitsUntilItsIndexHasArrived(t *testing.T) {
	d := t.TempDir()
	film := mp4(292)
	write(t, filepath.Join(d, "_unpack", "f.mp4"), film[:216])
	fu := &fakeUsenet{job: &download.UsenetJob{ID: 15, Queued: true, DestDir: d, Status: "DOWNLOADING", Size: mb, Left: mb}}
	r := newRig(t, "usenet", fu)
	s := r.status()
	if s.Ready || !strings.Contains(s.Reason, "index") || s.Contiguous != 216 {
		t.Fatalf("status: %+v", s)
	}
	// An MKV, or an MP4 with its index first, has no such wait.
	d2 := t.TempDir()
	write(t, filepath.Join(d2, "_unpack", "f.mp4"), []byte("\x00\x00\x00\x10ftypisom\x00\x00\x00\x00\x00\x00\x00\x0cmoovINDX\x00\x00\x01\x00mdat....."))
	r2 := newRig(t, "usenet", &fakeUsenet{job: &download.UsenetJob{ID: 15, Queued: true, DestDir: d2, Status: "DOWNLOADING", Size: mb}})
	if s := r2.status(); !s.Ready || s.Reason != "" {
		t.Fatalf("index first: %+v", s)
	}
}

func TestVolumesThatDisagreeAreNotUsed(t *testing.T) {
	film := mp4(290)
	cases := map[string]func(inter string){
		"a compressed volume": func(inter string) {
			write(t, filepath.Join(inter, "abc.part04.rar"), rar5VolumeWith("abc.mp4", film[300:], len(film), true, false, 1))
		},
		"a last volume of the wrong length": func(inter string) {
			write(t, filepath.Join(inter, "abc.part04.rar"), rar5Volume("abc.mp4", film[310:], len(film), true, false))
			write(t, filepath.Join(inter, "abc.part03.rar"), rar5Volume("abc.mp4", film[200:300], len(film), true, true))
		},
		"a volume that claims another total": func(inter string) {
			write(t, filepath.Join(inter, "abc.part04.rar"), rar5Volume("abc.mp4", film[300:], len(film)+5, true, false))
		},
		"a header promising more data than the volume holds": func(inter string) {
			v := rar5Volume("abc.mp4", film[300:], len(film), true, false)
			write(t, filepath.Join(inter, "abc.part04.rar"), v[:bytes.LastIndex(v, []byte("END-OF-VOLUME"))-8-5])
		},
		"a volume cut off inside its header": func(inter string) {
			v := rar5Volume("abc.mp4", film[300:], len(film), true, false)
			write(t, filepath.Join(inter, "abc.part04.rar"), v[:20])
		},
		"the old RAR format": func(inter string) {
			write(t, filepath.Join(inter, "abc.part04.rar"), append([]byte("Rar!\x1a\x07\x00"), film[300:]...))
		},
	}
	for name, spoil := range cases {
		inter, _, fu := volumes(t, film, "abc.mp4")
		spoil(inter)
		r := newRig(t, "usenet", fu)
		st := r.state()
		for _, rg := range st.ranges {
			if rg.Start >= 300 {
				t.Errorf("%s: the end is being served from a volume that cannot be trusted: %v", name, st.ranges)
			}
		}
		if st.contiguous() < 100 {
			t.Errorf("%s: the unpacked file should still be served: %v", name, st.ranges)
		}
	}
	// A volume belonging to some other file is ignored altogether.
	inter, _, fu := volumes(t, film, "abc.mp4")
	for k := 1; k <= 4; k++ {
		write(t, filepath.Join(inter, fmt.Sprintf("abc.part%02d.rar", k)), rar5Volume("other.mkv", film[:100], len(film), k > 1, k < 4))
	}
	if st := newRig(t, "usenet", fu).state(); len(st.volumes) != 0 || st.contiguous() != 100 {
		t.Fatalf("another file's volumes were used: %+v", st.ranges)
	}
}

func TestRarHeadersFromDamagedVolumes(t *testing.T) {
	good := rar5Volume("film.mkv", []byte("0123456789"), 40, true, true)
	h, err := parseRar5(good)
	if err != nil || h.name != "film.mkv" || h.size != 10 || h.unpacked != 40 || !h.stored || string(good[h.offset:h.offset+h.size]) != "0123456789" {
		t.Fatalf("a good header: %+v %v", h, err)
	}
	if h, err := parseRar5(rar5VolumeWith("film.mkv", []byte("0123456789"), 40, true, true, 1)); err != nil || h.stored {
		t.Fatalf("a compressed file was read as stored: %+v %v", h, err)
	}
	// A name with folders in it keeps only its last part.
	if h, _ := parseRar5(rar5Volume("../../etc/film.mkv", []byte("x"), 1, false, false)); h == nil || h.name != "film.mkv" {
		t.Fatalf("name: %+v", h)
	}
	// Cut short anywhere, it is refused, never a crash.
	for n := range int(h.offset) {
		if h, err := parseRar5(good[:n]); err == nil {
			t.Fatalf("cut to %d bytes it was still accepted: %+v", n, h)
		}
	}
	// Every single-byte corruption either fails or stays inside the bytes.
	for i := range good {
		for _, x := range []byte{0x00, 0x7f, 0x80, 0xff} {
			bad := append([]byte{}, good...)
			bad[i] = x
			if h, err := parseRar5(bad); err == nil && (h.offset < 0 || h.offset > int64(len(bad)) || h.size < 0 || h.unpacked < 0) {
				t.Fatalf("byte %d = %#x gave %+v", i, x, h)
			}
		}
	}
	// Numbers that run on for ever, or do not fit in 64 bits.
	for _, b := range [][]byte{bytes.Repeat([]byte{0xff}, 40), append(bytes.Repeat([]byte{0x80}, 9), 0x02)} {
		if _, _, err := vint(b, 0); err == nil {
			t.Fatalf("vint accepted %x", b)
		}
	}
}

func FuzzRar5Header(f *testing.F) {
	f.Add(rar5Volume("film.mkv", []byte("0123456789"), 40, true, true))
	f.Add(rar5VolumeWith("film.mkv", []byte("0123456789"), 40, true, true, 3))
	f.Add(append(append([]byte{}, rar5Signature...), bytes.Repeat([]byte{0xff}, 64)...))
	f.Add([]byte("Rar!\x1a\x07\x00"))
	f.Fuzz(func(t *testing.T, b []byte) {
		h, err := parseRar5(b)
		if err != nil {
			return
		}
		if h.offset < 0 || h.offset > int64(len(b)) || h.size < 0 || h.unpacked < 0 || h.name == "" || strings.ContainsAny(h.name, `/\`) {
			t.Fatalf("accepted a header that points outside its bytes: %+v", h)
		}
	})
}

func TestPreparingAnNZBGetJob(t *testing.T) {
	d := t.TempDir()
	write(t, filepath.Join(d, "_unpack", "Film.2024.mkv"), []byte("x"))
	fu := &fakeUsenet{job: &download.UsenetJob{ID: 7, Queued: true, DestDir: d, Status: "PAUSED", Size: mb}}
	r := newRig(t, "usenet", fu)
	r.setRow(func(row *Row) { row.Paused = true })
	for range 2 {
		if _, err := r.svc.Prepare(context.Background(), 5, -1, -1); err != nil {
			t.Fatal(err)
		}
	}
	if fu.prepared != 2 || r.resumed != 1 {
		t.Fatalf("moved to the front %d times, resumed through Marrow %d times", fu.prepared, r.resumed)
	}
}

// The usenet counterpart of the torrent test: a film unpacked a little at a
// time, with volumes arriving out of order, always reads as itself.
func TestOnlyTheFilmsOwnBytesAreSentFromVolumes(t *testing.T) {
	rnd := rand.New(rand.NewSource(3))
	film := make([]byte, 10_000)
	for i := range film {
		film[i] = byte(1 + rnd.Intn(255))
	}
	const vols, per = 10, 1000
	inter := t.TempDir()
	unpack := filepath.Join(inter, "_unpack", "film.mkv")
	write(t, unpack, nil)
	fu := &fakeUsenet{job: &download.UsenetJob{ID: 14, Queued: true, DestDir: inter, Status: "DOWNLOADING", Size: mb}}
	for k := 1; k <= vols; k++ {
		fu.job.Files = append(fu.job.Files, download.UsenetFile{ID: int64(k), Name: fmt.Sprintf("film.part%02d.rar", k), Size: per, Remaining: per})
	}
	r := newRig(t, "usenet", fu)
	srv := r.server()
	r.svc.Wait = 20_000_000
	unpacked := 0
	for _, k := range rnd.Perm(vols) {
		k++
		write(t, filepath.Join(inter, fmt.Sprintf("film.part%02d.rar", k)), rar5Volume("film.mkv", film[(k-1)*per:k*per], len(film), k > 1, k < vols))
		fu.set(func() {
			for i := range fu.job.Files {
				if fu.job.Files[i].ID == int64(k) {
					fu.job.Files[i].Remaining = 0
				}
			}
		})
		// Unpacking creeps forward through whatever volumes are in order.
		for unpacked < len(film) && isFile(filepath.Join(inter, fmt.Sprintf("film.part%02d.rar", unpacked/per+1))) && rnd.Intn(3) > 0 {
			f, _ := os.OpenFile(unpack, os.O_APPEND|os.O_WRONLY, 0)
			f.Write(film[unpacked : unpacked+per/2])
			f.Close()
			unpacked += per / 2
		}
		for range 6 {
			start := rnd.Intn(len(film))
			res := get(t, srv.URL, rangeOf(int64(start), int64(min(start+1500, len(film)))))
			if res.code == 206 && !bytes.Equal(res.body, film[start:start+len(res.body)]) {
				t.Fatalf("bytes at %d are not the film's", start)
			}
			if res.code != 206 && res.code != 503 {
				t.Fatalf("got %d", res.code)
			}
		}
	}
	// Every volume is here: the whole film can be read before unpacking ends.
	var all []byte
	for len(all) < len(film) {
		res := get(t, srv.URL, rangeOf(int64(len(all)), int64(len(film))))
		if res.code != 206 || len(res.body) == 0 {
			t.Fatalf("at %d of %d (unpacked %d): %d", len(all), len(film), unpacked, res.code)
		}
		all = append(all, res.body...)
	}
	if !bytes.Equal(all, film) {
		t.Fatal("the film read through its volumes differs from the film")
	}
}
