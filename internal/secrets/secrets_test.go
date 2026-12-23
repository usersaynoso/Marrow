package secrets

import (
	"bytes"
	"strings"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	b := NewWithKey(bytes.Repeat([]byte{7}, 32))
	c, err := b.Encrypt("hunter2")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c, "hunter2") || !strings.HasPrefix(c, prefix) {
		t.Fatalf("not sealed: %s", c)
	}
	c2, _ := b.Encrypt("hunter2")
	if c == c2 {
		t.Fatal("two seals of one value must differ")
	}
	p, err := b.Decrypt(c)
	if err != nil || p != "hunter2" {
		t.Fatalf("got %q %v", p, err)
	}
	other := NewWithKey(bytes.Repeat([]byte{8}, 32))
	if _, err := other.Decrypt(c); err == nil {
		t.Fatal("wrong master key must fail")
	}
	tampered := c[:len(c)-2] + "AA"
	if _, err := b.Decrypt(tampered); err == nil {
		t.Fatal("tampered ciphertext must fail")
	}
}

func TestGeneratedKeyPersists(t *testing.T) {
	dir := t.TempDir()
	a, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := a.Encrypt("x")
	b, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := b.Decrypt(c); err != nil || p != "x" {
		t.Fatalf("second open: %q %v", p, err)
	}
}

func TestMaskAndMerge(t *testing.T) {
	stored := map[string]any{"host": "h", "password": "pw", "api_key": "k"}
	m := MaskMap(stored)
	if m["password"] != Mask || m["api_key"] != Mask || m["host"] != "h" {
		t.Fatalf("mask: %v", m)
	}
	merged := MergeMasked(map[string]any{"host": "h2", "password": Mask, "api_key": "new"}, stored)
	if merged["password"] != "pw" || merged["api_key"] != "new" || merged["host"] != "h2" {
		t.Fatalf("merge: %v", merged)
	}
}
