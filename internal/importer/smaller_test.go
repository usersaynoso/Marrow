package importer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func size(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

// A copy of the same quality is "no better" and is skipped, unless the title's
// preset takes a much smaller copy in its place.
func TestSmallerCopyOfTheSameQualityReplaces(t *testing.T) {
	e := newEnv(t)
	id := e.movie("Alien", 1979, 0)
	first := e.enqueue(id, "Alien.1979.1080p.WEB-DL-A", e.download("a", map[string]int{"Alien.1979.1080p.WEB-DL-A.mkv": 1000}), "torrent", "")
	_ = e.svc.Import(e.ctx, first, false)
	kept := filepath.Join(e.root, "Alien (1979)", "Alien (1979) [WEBDL-1080p].mkv")
	if !exists(kept) || size(t, kept) != 1000 {
		t.Fatalf("first import: %v", e.keys(id))
	}

	// The preset does not ask for it: the smaller copy is skipped.
	same := e.enqueue(id, "Alien.1979.1080p.WEB-DL-B", e.download("b", map[string]int{"Alien.1979.1080p.WEB-DL-B.mkv": 600}), "torrent", "")
	_ = e.svc.Import(e.ctx, same, false)
	if size(t, kept) != 1000 {
		t.Fatal("a copy of the same quality replaced the file without being asked to")
	}

	var asked [][2]int64
	e.svc.Smaller = func(_ context.Context, _ int64, fresh, held int64) bool {
		asked = append(asked, [2]int64{fresh, held})
		return fresh*10 <= held*8
	}
	// Only a little smaller: still skipped.
	nearly := e.enqueue(id, "Alien.1979.1080p.WEB-DL-C", e.download("c", map[string]int{"Alien.1979.1080p.WEB-DL-C.mkv": 900}), "torrent", "")
	_ = e.svc.Import(e.ctx, nearly, false)
	if size(t, kept) != 1000 {
		t.Fatal("a copy that is only a little smaller replaced the file")
	}
	// A good deal smaller: it takes the file's place, and the old one waits in the trash.
	small := e.enqueue(id, "Alien.1979.1080p.WEB-DL-D", e.download("d", map[string]int{"Alien.1979.1080p.WEB-DL-D.mkv": 600}), "torrent", "")
	_ = e.svc.Import(e.ctx, small, false)
	if got := e.keys(id); len(got) != 1 || size(t, kept) != 600 {
		t.Fatalf("the smaller copy did not replace the file: %v, %d bytes", got, size(t, kept))
	}
	if len(asked) != 2 || asked[1] != [2]int64{600, 1000} {
		t.Errorf("sizes compared: %v", asked)
	}
	trash, _ := e.files.TrashList(e.ctx)
	if len(trash) != 1 || trash[0].Size != 1000 {
		t.Fatalf("trash: %+v", trash)
	}
	// A lower quality is never taken, however small.
	worse := e.enqueue(id, "Alien.1979.720p.WEB-DL-E", e.download("e", map[string]int{"Alien.1979.720p.WEB-DL-E.mkv": 100}), "torrent", "")
	_ = e.svc.Import(e.ctx, worse, false)
	if got := e.keys(id); len(got) != 1 || size(t, kept) != 600 {
		t.Fatalf("a worse copy replaced the file: %v", got)
	}
}
