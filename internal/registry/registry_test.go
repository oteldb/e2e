package registry

import (
	"strings"
	"testing"
)

// The docker.io upstream and override_path are the two settings that silently break pulls when
// they regress, so they are asserted rather than left to review. See the package doc.
func TestMirrorsSpelling(t *testing.T) {
	m := Mirrors("10.0.0.1:5000")

	docker, ok := m["docker.io"]
	if !ok {
		t.Fatal("docker.io is not mirrored")
	}
	if !strings.Contains(docker, `server = "https://registry-1.docker.io"`) {
		t.Errorf("docker.io upstream must be registry-1.docker.io, got:\n%s", docker)
	}
	if strings.Contains(docker, `server = "https://docker.io"`) {
		t.Error("docker.io upstream is a website; containerd caches its HTML as a manifest")
	}
	if !strings.Contains(docker, `[host."http://10.0.0.1:5000/v2/docker.io"]`) {
		t.Errorf("docker.io mirror endpoint is wrong:\n%s", docker)
	}

	for domain, toml := range m {
		if !strings.Contains(toml, "override_path = true") {
			t.Errorf("%s: override_path must be true or containerd doubles the /v2 prefix", domain)
		}
		if !strings.Contains(toml, `capabilities = ["pull", "resolve"]`) {
			t.Errorf("%s: missing capabilities", domain)
		}
	}

	// The registry addressed as itself: no /v2/<domain> prefix, and plain HTTP means skip_verify.
	self, ok := m["10.0.0.1:5000"]
	if !ok {
		t.Fatal("the registry has no entry keyed on its own host")
	}
	if !strings.Contains(self, `[host."http://10.0.0.1:5000"]`) || !strings.Contains(self, "skip_verify = true") {
		t.Errorf("registry self-entry is wrong:\n%s", self)
	}
}
