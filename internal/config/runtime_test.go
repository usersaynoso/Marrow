package config

import "testing"

func fake(files map[string]string, envs map[string]string) probe {
	return probe{
		exists: func(p string) bool { _, ok := files[p]; return ok },
		read:   func(p string) string { return files[p] },
		getenv: func(k string) string { return envs[k] },
		goos:   "linux", goarch: "amd64",
	}
}

func TestDetect(t *testing.T) {
	cases := []struct {
		name      string
		files     map[string]string
		envs      map[string]string
		kind      string
		container bool
		service   string
	}{
		{"bare", nil, nil, "bare", false, ""},
		{"dockerenv", map[string]string{"/.dockerenv": ""}, nil, "docker", true, ""},
		{"cgroup", map[string]string{"/proc/1/cgroup": "0::/docker/abc"}, nil, "docker", true, ""},
		{"podman", map[string]string{"/run/.containerenv": ""}, nil, "podman", true, ""},
		{"k8s", nil, map[string]string{"KUBERNETES_SERVICE_HOST": "10.0.0.1"}, "kubernetes", true, ""},
		{"systemd", nil, map[string]string{"INVOCATION_ID": "x"}, "bare", false, "systemd"},
		{"systemd ignored in docker", map[string]string{"/.dockerenv": ""}, map[string]string{"INVOCATION_ID": "x"}, "docker", true, ""},
	}
	for _, c := range cases {
		r := detect(fake(c.files, c.envs))
		if r.Kind != c.kind || r.InContainer != c.container || r.Service != c.service {
			t.Errorf("%s: got %+v", c.name, r)
		}
	}
}
