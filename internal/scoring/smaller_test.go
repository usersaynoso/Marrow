package scoring

import (
	"strings"
	"testing"
)

// "Replace with a smaller copy": a release of the same quality step that is a
// good deal smaller than the file on disk may take its place, but only when
// the preset says so and the search was asked for by hand.
func TestSmallerCopyReplaces(t *testing.T) {
	p := Builtins()[1] // Balanced; WEB-DL 1080p is tier 3, the cutoff
	held := Context{RuntimeSeconds: 7200, OriginalLanguage: "en", CurrentTier: ip(3), CurrentBytes: 10 * gib}
	small, nearly, lower := cand("F.2020.1080p.WEB-DL.x264-B", 6, 50), cand("F.2020.1080p.WEB-DL.x264-C", 9, 50), cand("F.2020.1080p.WEBRip.x264-A", 3, 50)

	// Off (the default): the same step is never an upgrade, whatever its size.
	byHand := held
	byHand.AllowSmaller = true
	if d := Evaluate(p, small, byHand); d.Accepted {
		t.Fatal("the toggle is off: a smaller copy must not replace the file")
	}

	p.TieBreakers.SmallerReplaces = true
	// On, but an automatic search: still refused, or the library would be fetched again and again.
	if d := Evaluate(p, small, held); d.Accepted {
		t.Fatal("an automatic search must never swap a file for a smaller one")
	}
	// On, by hand: 6 GB replaces 10 GB.
	if d := Evaluate(p, small, byHand); !d.Accepted {
		t.Fatalf("a much smaller copy of the same quality should be accepted: %v", d.Rejections)
	}
	// 9 GB is not at least a fifth smaller.
	d := Evaluate(p, nearly, byHand)
	if d.Accepted {
		t.Fatal("a copy that is only a little smaller should not replace the file")
	}
	if len(d.Rejections) == 0 || !strings.Contains(d.Rejections[0], "smaller") {
		t.Errorf("the reason should say how much smaller it must be: %v", d.Rejections)
	}
	// A lower step is never taken, however small.
	if d := Evaluate(p, lower, byHand); d.Accepted {
		t.Fatal("a lower quality must not replace the file")
	}
	// The size on disk is unknown: nothing to compare with.
	unknown := byHand
	unknown.CurrentBytes = 0
	if d := Evaluate(p, small, unknown); d.Accepted {
		t.Fatal("with no size on record nothing can be called smaller")
	}
	// It also works where upgrades are switched off altogether.
	stop := flagship()
	stop.TieBreakers.SmallerReplaces = true
	first := Evaluate(stop, small, Context{RuntimeSeconds: 7200, OriginalLanguage: "en"})
	if !first.Accepted {
		t.Skipf("the flagship preset does not take this release at all: %v", first.Rejections)
	}
	on := Context{RuntimeSeconds: 7200, OriginalLanguage: "en", CurrentTier: ip(first.Tier), CurrentBytes: 10 * gib, AllowSmaller: true}
	if d := Evaluate(stop, small, on); !d.Accepted {
		t.Fatalf("a smaller copy should replace the file even with upgrades off: %v", d.Rejections)
	}
}

func TestSmallerEnough(t *testing.T) {
	for _, c := range []struct {
		fresh, held int64
		want        bool
	}{{8, 10, true}, {81, 100, false}, {0, 10, false}, {5, 0, false}, {10, 10, false}} {
		if got := SmallerEnough(c.fresh, c.held); got != c.want {
			t.Errorf("SmallerEnough(%d, %d) = %v", c.fresh, c.held, got)
		}
	}
}
