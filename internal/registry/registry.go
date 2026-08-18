// Package registry points a kind cluster's containerd at a local OCI registry: as a pull-through
// mirror for the upstream registries the suite's manifests reference, and as the home of the
// images the fast build path pushes.
//
// It is opt-in (E2E_REGISTRY). Without it the suite side-loads its images with `kind load` and the
// nodes pull everything else straight from upstream, exactly as they always have.
//
// The hosts.toml this writes is modelled on the containerd config running on the author's own
// cluster (tdakkota/nixfra, modules/registry-mirrors.nix) rather than invented here, because two
// of its details are load-bearing and easy to "simplify" back into a broken state:
//
//   - docker.io's upstream MUST be https://registry-1.docker.io. "https://docker.io" is a website:
//     containerd follows the fallback, gets HTML, and caches it in the content store as if it were
//     a manifest. Every later pull of that image then fails with `unexpected media type text/html
//     for sha256:...` — and it stays broken across containerd restarts until the poisoned blob is
//     evicted by hand (`ctr -n k8s.io content rm sha256:...`).
//   - override_path MUST be true. The mirror is addressed as <registry>/v2/<domain>, and without
//     it containerd appends its own /v2/<repo> to that path and requests
//     .../v2/docker.io/v2/library/alpine/manifests/3.21, which 404s.
//
// A third property is worth knowing but cannot be configured around: a pull-through mirror may
// re-digest what it caches (Zot serves an alpine index digest that differs from Docker Hub's), so
// pulls pinned to an upstream digest rather than a tag are inherently fragile through one.
package registry

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2" //nolint:revive,staticcheck // dot-import is the Ginkgo idiom.

	"github.com/oteldb/e2e/internal/shell"
)

// mirrored are the upstream registries the suite's own manifests and images come from, mapped to
// the server containerd should fall back to when the mirror cannot serve a blob. The author's
// cluster mirrors a longer list; these are the ones an e2e run actually reaches for.
var mirrored = map[string]string{
	"docker.io":       "https://registry-1.docker.io",
	"ghcr.io":         "https://ghcr.io",
	"quay.io":         "https://quay.io",
	"registry.k8s.io": "https://registry.k8s.io",
}

// certsDir is containerd's per-registry config directory, selected by the config_path set in
// kind.yaml's containerdConfigPatches.
const certsDir = "/etc/containerd/certs.d"

// Configure writes a hosts.toml for every mirrored registry (and for the registry itself) onto
// each node of the kind cluster, then restarts containerd to pick them up. registry is a
// host:port addressed over plain HTTP.
func Configure(kindCluster, registry string) error {
	nodes, err := shell.Output("kind", "get", "nodes", "--name", kindCluster)
	if err != nil {
		return fmt.Errorf("list kind nodes: %w", err)
	}

	url := "http://" + registry
	for _, node := range strings.Fields(nodes) {
		By(fmt.Sprintf("pointing containerd on %s at %s", node, registry))
		for domain, upstream := range mirrored {
			// The mirror lives under a per-domain path prefix, hence override_path.
			if err := writeHosts(node, domain, upstream, url+"/v2/"+domain, false); err != nil {
				return err
			}
		}
		// The registry addressed as itself, so the images we push to it resolve by their own tag.
		// No path prefix here, and plain HTTP means skip_verify.
		if err := writeHosts(node, registry, url, url, true); err != nil {
			return err
		}
		if _, err := shell.Run(shell.Command("docker", "exec", node, "systemctl", "restart", "containerd")); err != nil {
			return fmt.Errorf("restart containerd on %s: %w", node, err)
		}
	}
	return nil
}

// writeHosts installs one registry's hosts.toml on a node.
func writeHosts(node, domain, upstream, host string, skipVerify bool) error {
	dir := certsDir + "/" + domain
	if _, err := shell.Run(shell.Command("docker", "exec", node, "mkdir", "-p", dir)); err != nil {
		return fmt.Errorf("create %s on %s: %w", dir, node, err)
	}

	cmd := shell.Command("docker", "exec", "-i", node, "sh", "-c", "cat > "+dir+"/hosts.toml")
	cmd.Stdin = strings.NewReader(HostsTOML(upstream, host, skipVerify))
	if _, err := shell.Run(cmd); err != nil {
		return fmt.Errorf("write %s/hosts.toml on %s: %w", dir, node, err)
	}
	return nil
}

// HostsTOML renders one registry's containerd hosts.toml. upstream is the server containerd falls
// back to, host is the mirror endpoint, and skipVerify disables TLS verification for it.
func HostsTOML(upstream, host string, skipVerify bool) string {
	return fmt.Sprintf(`server = %q

[host.%q]
  capabilities = ["pull", "resolve"]
  override_path = true
  skip_verify = %t
`, upstream, host, skipVerify)
}

// Mirrors returns the mirror endpoint and hosts.toml for every registry Configure would write on a
// node, keyed by the containerd certs.d directory name. Exported so the rendering can be inspected
// and tested without a cluster.
func Mirrors(registry string) map[string]string {
	url := "http://" + registry
	out := make(map[string]string, len(mirrored)+1)
	for domain, upstream := range mirrored {
		out[domain] = HostsTOML(upstream, url+"/v2/"+domain, false)
	}
	out[registry] = HostsTOML(url, url, true)
	return out
}
