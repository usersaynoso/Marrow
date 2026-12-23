package api

import (
	"net/http"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
)

// Services on the home page are off until an admin switches them on.
func TestPortalSwitch(t *testing.T) {
	e := newEnv(t)
	e.setup()
	var got struct {
		Enabled bool `json:"enabled"`
	}
	viewer := e.as(auth.RoleViewer)
	r := viewer.do("GET", "/api/v1/portal/settings", nil, nil)
	if r.code != http.StatusOK {
		t.Fatalf("a viewer could not read the switch: %d %s", r.code, r.body)
	}
	r.json(t, &got)
	if got.Enabled {
		t.Fatal("services should be hidden until switched on")
	}
	on := map[string]any{"enabled": true}
	if r := viewer.do("PUT", "/api/v1/portal/settings", on, nil); r.code != http.StatusForbidden {
		t.Errorf("a viewer changed the switch: %d", r.code)
	}
	if r := e.as(auth.RoleEditor).do("PUT", "/api/v1/portal/settings", on, nil); r.code != http.StatusForbidden {
		t.Errorf("an editor changed the switch: %d", r.code)
	}
	if r := e.do("PUT", "/api/v1/portal/settings", on, nil); r.code != http.StatusOK {
		t.Fatalf("an admin could not switch services on: %d %s", r.code, r.body)
	}
	viewer.do("GET", "/api/v1/portal/settings", nil, nil).json(t, &got)
	if !got.Enabled {
		t.Fatal("the switch did not stay on")
	}
	e.do("PUT", "/api/v1/portal/settings", map[string]any{"enabled": false}, nil)
	viewer.do("GET", "/api/v1/portal/settings", nil, nil).json(t, &got)
	if got.Enabled {
		t.Fatal("the switch did not go off again")
	}
}
