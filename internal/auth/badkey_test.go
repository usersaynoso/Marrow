package auth

import (
	"context"
	"testing"
)

// A wrong API key is refused even from an address that "Trust my home network"
// would let in without one: apps check a key by whether the request succeeds.
func TestBadAPIKeyNeverFallsBackToLANTrust(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()
	mustUser(t, s, "owner", RoleAdmin, "a-long-password")
	cfg := s.Config(ctx)
	cfg.LANTrust = true
	if err := s.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Authenticate(req("192.168.1.20:1", nil)); p == nil || p.Via != "lan" {
		t.Fatalf("LAN client without a key: %+v", p)
	}
	for name, hdr := range map[string]map[string]string{
		"X-Api-Key": {"X-Api-Key": "mrw_not-a-real-key"},
		"Bearer":    {"Authorization": "Bearer mrw_not-a-real-key"},
	} {
		if p, err := s.Authenticate(req("192.168.1.20:1", hdr)); p != nil || err != nil {
			t.Errorf("%s: a wrong key from the LAN was let in: %+v %v", name, p, err)
		}
		if p, err := s.Authenticate(req("127.0.0.1:1", hdr)); p != nil || err != nil {
			t.Errorf("%s: a wrong key from this machine was let in: %+v %v", name, p, err)
		}
	}
}
