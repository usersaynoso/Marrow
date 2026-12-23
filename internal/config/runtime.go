package config

import (
	"os"
	"runtime"
	"strings"
)

// Runtime describes where Marrow is running. The UI uses it to hide every
// Docker hint on bare metal and to show native paths and service status
// instead.
type Runtime struct {
	InContainer bool   `json:"in_container"`
	Kind        string `json:"kind"`    // docker, podman, kubernetes, lxc, bare
	OS          string `json:"os"`      // linux, darwin, windows
	Arch        string `json:"arch"`    // amd64, arm64
	Service     string `json:"service"` // systemd, launchd, windows-service, or ""
	Version     string `json:"version"`
	// Desktop is set by the desktop app: the server belongs to the signed-in
	// user, with an icon and a start-at-sign-in switch.
	Desktop bool `json:"desktop"`
}

// probe abstracts the filesystem and environment so detection is testable.
type probe struct {
	exists  func(string) bool
	read    func(string) string
	getenv  func(string) string
	goos    string
	goarch  string
	ppidOne bool
}

func realProbe() probe {
	return probe{
		exists: func(p string) bool { _, err := os.Stat(p); return err == nil },
		read: func(p string) string {
			b, err := os.ReadFile(p)
			if err != nil {
				return ""
			}
			return string(b)
		},
		getenv:  os.Getenv,
		goos:    runtime.GOOS,
		goarch:  runtime.GOARCH,
		ppidOne: os.Getppid() == 1,
	}
}

// Detect inspects the real process environment.
func Detect() Runtime { return detect(realProbe()) }

func detect(p probe) Runtime {
	r := Runtime{Kind: "bare", OS: p.goos, Arch: p.goarch, Version: Version}
	cgroup := p.read("/proc/1/cgroup") + p.read("/proc/self/mountinfo")
	switch {
	case p.getenv("KUBERNETES_SERVICE_HOST") != "":
		r.Kind = "kubernetes"
	case p.exists("/run/.containerenv") || p.getenv("container") == "podman":
		r.Kind = "podman"
	case p.exists("/.dockerenv") || p.getenv("MARROW_DOCKER") == "1" ||
		strings.Contains(cgroup, "/docker/") || strings.Contains(cgroup, "/docker-") ||
		strings.Contains(cgroup, "/containerd/") || strings.Contains(cgroup, "overlay/containers"):
		r.Kind = "docker"
	case p.getenv("container") == "lxc" || strings.Contains(cgroup, "/lxc/"):
		r.Kind = "lxc"
	}
	r.InContainer = r.Kind != "bare"
	if !r.InContainer {
		switch {
		case p.getenv("INVOCATION_ID") != "" || p.getenv("JOURNAL_STREAM") != "":
			r.Service = "systemd"
		case p.goos == "darwin" && (p.getenv("XPC_SERVICE_NAME") != "" && p.getenv("XPC_SERVICE_NAME") != "0") && p.ppidOne:
			r.Service = "launchd"
		case p.goos == "windows" && p.getenv("MARROW_WINDOWS_SERVICE") == "1":
			r.Service = "windows-service"
		}
	}
	return r
}
