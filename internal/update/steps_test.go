package update

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/config"
)

// everyFile is what a complete release carries, as docs/releasing.md lists it.
var everyFile = []string{
	"Marrow-0.1.8-Windows-64-bit-Setup.exe", "Marrow-0.1.8-macOS-Apple-Silicon.dmg", "Marrow-0.1.8-macOS-Intel.dmg",
	"Marrow-0.1.8-Linux-Intel-AMD-64-bit.tar.gz", "Marrow-0.1.8-Linux-ARM-64-bit.tar.gz", "Marrow-0.1.8-Linux-ARM-32-bit.tar.gz",
	"Marrow-0.1.8-Debian-Ubuntu-Intel-AMD.deb", "Marrow-0.1.8-Debian-Ubuntu-ARM.deb",
	"Marrow-0.1.8-Fedora-RedHat-Intel-AMD.rpm", "Marrow-0.1.8-Fedora-RedHat-ARM.rpm",
	"Marrow-0.1.8-Alpine-Intel-AMD.apk", "Marrow-0.1.8-Alpine-ARM.apk",
}

func steps(rt config.Runtime) *How {
	return howTo("0.1.8", rt, func(f string) bool { return slices.Contains(everyFile, f) })
}

func commands(g Guide) (out []string) {
	for _, s := range g.Steps {
		if s.Command != "" {
			out = append(out, s.Command)
		}
	}
	return out
}

func TestDockerSteps(t *testing.T) {
	how := steps(config.Runtime{InContainer: true, Kind: "docker", OS: "linux", Arch: "amd64"})
	if how == nil || len(how.Guides) != 2 || !strings.Contains(how.Intro, "latest") {
		t.Fatalf("%+v", how)
	}
	if got, want := commands(how.Guides[0]), []string{"docker compose pull", "docker compose up -d"}; !slices.Equal(got, want) {
		t.Errorf("compose: %q", got)
	}
	if got, want := commands(how.Guides[1]), []string{"docker ps", "docker inspect marrow", "docker pull ghcr.io/usersaynoso/marrow:0.1.8", "docker stop marrow", "docker rm marrow"}; !slices.Equal(got, want) {
		t.Errorf("run: %q", got)
	}
	last := how.Guides[1].Steps[len(how.Guides[1].Steps)-1]
	if last.Command != "" || !strings.Contains(last.Text, "same command as before") || !strings.Contains(last.Text, Image+":0.1.8") {
		t.Errorf("the run command was made up, or the image not named: %+v", last)
	}
	how = steps(config.Runtime{InContainer: true, Kind: "podman", OS: "linux", Arch: "amd64"})
	if got := commands(how.Guides[0]); got[0] != "podman compose pull" {
		t.Errorf("podman: %q", got)
	}
	how = steps(config.Runtime{InContainer: true, Kind: "kubernetes", OS: "linux", Arch: "amd64"})
	if len(how.Guides) != 1 || !strings.Contains(how.Guides[0].Steps[0].Text, Image+":0.1.8") {
		t.Errorf("kubernetes: %+v", how)
	}
}

func TestStepsForEachSystem(t *testing.T) {
	for _, c := range []struct {
		rt     config.Runtime
		guides int
		has    []string // in this order
		hasNot string
	}{
		{config.Runtime{Kind: "bare", OS: "windows", Arch: "amd64", Desktop: true}, 1, []string{"Marrow-0.1.8-Windows-64-bit-Setup.exe", "closes Marrow", "Start menu"}, "docker"},
		{config.Runtime{Kind: "bare", OS: "darwin", Arch: "arm64", Desktop: true, Service: "launchd"}, 1, []string{"Marrow-0.1.8-macOS-Apple-Silicon.dmg", "Quit Marrow", "drag Marrow onto Applications", "Open Marrow"}, "launchctl"},
		{config.Runtime{Kind: "bare", OS: "darwin", Arch: "amd64", Service: "launchd"}, 1, []string{"Marrow-0.1.8-macOS-Intel.dmg", "launchctl unload", "drag Marrow", "launchctl load"}, "Quit Marrow"},
		{config.Runtime{Kind: "bare", OS: "linux", Arch: "amd64", Service: "systemd"}, 4, []string{"sudo apt install ./Marrow-0.1.8-Debian-Ubuntu-Intel-AMD.deb", "sudo dnf install ./Marrow-0.1.8-Fedora-RedHat-Intel-AMD.rpm", "apk add --allow-untrusted ./Marrow-0.1.8-Alpine-Intel-AMD.apk", "tar -xzf Marrow-0.1.8-Linux-Intel-AMD-64-bit.tar.gz", "Stop Marrow", "Copy marrow", "Start Marrow"}, "install.sh"},
		{config.Runtime{Kind: "bare", OS: "linux", Arch: "arm64", Desktop: true}, 4, []string{"tar -xzf Marrow-0.1.8-Linux-ARM-64-bit.tar.gz", "Quit Marrow", "./Marrow-0.1.8-Linux-ARM-64-bit/install.sh", "Debian-Ubuntu-ARM.deb"}, "Copy marrow"},
		{config.Runtime{Kind: "bare", OS: "linux", Arch: "arm"}, 1, []string{"https://github.com/usersaynoso/Marrow/releases/download/v0.1.8/Marrow-0.1.8-Linux-ARM-32-bit.tar.gz"}, "apt"},
		{config.Runtime{InContainer: true, Kind: "lxc", OS: "linux", Arch: "amd64"}, 4, []string{"apt install"}, "docker"},
	} {
		name := fmt.Sprintf("%s/%s desktop=%v", c.rt.OS, c.rt.Arch, c.rt.Desktop)
		how := steps(c.rt)
		if how == nil || len(how.Guides) != c.guides {
			t.Errorf("%s: %+v", name, how)
			continue
		}
		b := how.Intro
		for _, g := range how.Guides {
			if len(how.Guides) > 1 && g.Title == "" {
				t.Errorf("%s: a guide without a title", name)
			}
			for _, s := range g.Steps {
				b += "\n" + s.Text + "\n" + s.Command
			}
		}
		rest := b
		for _, want := range c.has {
			i := strings.Index(rest, want)
			if i < 0 {
				t.Errorf("%s: no %q, or out of order, in\n%s", name, want, b)
				break
			}
			rest = rest[i:]
		}
		if strings.Contains(b, c.hasNot) || strings.Contains(b, "\u2014") {
			t.Errorf("%s: %q or a dash in\n%s", name, c.hasNot, b)
		}
	}
	for _, rt := range []config.Runtime{{Kind: "bare", OS: "freebsd", Arch: "amd64"}, {Kind: "bare", OS: "windows", Arch: "arm64"}} {
		if how := steps(rt); how != nil {
			t.Errorf("%s/%s: %+v", rt.OS, rt.Arch, how)
		}
	}
}

// Only files the release really has are named.
func TestNoStepsForMissingFiles(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		rt     config.Runtime
		guides int
	}{
		{config.Runtime{Version: "0.1.2", Kind: "bare", OS: "linux", Arch: "amd64"}, 1},
		{config.Runtime{Version: "0.1.2", Kind: "bare", OS: "windows", Arch: "amd64"}, 0},
	} {
		s, _ := newService(t, c.rt, strings.Replace(releases, "v0.1.10", "v0.0.1", 1), 200)
		_ = s.SaveConfig(ctx, Config{Channel: Beta})
		st, _ := s.Check(ctx)
		if st.Latest == nil || st.Latest.Version != "0.1.4" || (st.Latest.How == nil) != (c.guides == 0) || (st.Latest.How != nil && len(st.Latest.How.Guides) != c.guides) {
			b, _ := json.Marshal(st.Latest)
			t.Errorf("%s: %s", c.rt.OS, b)
		}
	}
}
