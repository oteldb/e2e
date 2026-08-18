// Package cfg centralizes the environment-driven knobs for the e2e suite so the fast local
// iteration path (rebuild oteldb from /src/oteldb/oteldb, reload into kind, redeploy) is a matter
// of a couple of env vars rather than code edits.
package cfg

import (
	"strings"

	"github.com/oteldb/e2e/internal/shell"
)

// Config holds the resolved suite configuration.
type Config struct {
	// OteldbSrc is the local oteldb server source tree that the fast build path compiles.
	OteldbSrc string
	// OperatorSrc is the local operator source tree (Makefile-driven deploy).
	OperatorSrc string

	// OteldbImage / OperatorImage are the locally built image tags. They MUST match spec.image in
	// manifests/cluster.yaml (oteldb) and the operator deploy IMG respectively — except under
	// Registry, which prefixes both and overrides spec.image on the applied CR.
	OteldbImage   string
	OperatorImage string

	// Registry, when set (E2E_REGISTRY=host:port), is a plain-HTTP OCI registry that the suite
	// pushes its built images to and points the kind nodes at, both for those images and as a
	// pull-through mirror for the upstream registries. Empty — the default — keeps the
	// `kind load` side-load path and leaves the nodes pulling from upstream directly, so a run
	// without a registry behaves exactly as it always has.
	Registry string

	// KindCluster is the kind cluster name.
	KindCluster string
	// KindConfig is the path to the kind cluster config (multi-node).
	KindConfig string

	// Namespace is where the OtelDBCluster and its dev etcd live.
	Namespace string
	// ClusterName is the OtelDBCluster metadata.name (== the StatefulSet/Service name).
	ClusterName string
	// OperatorNamespace is where the controller-manager is deployed by `make deploy`.
	OperatorNamespace string

	// SkipBuild reuses already-loaded images (skip host compile + kind load).
	SkipBuild bool
	// KeepCluster leaves the kind cluster running after the suite (for debugging).
	KeepCluster bool
	// ReuseCluster assumes the kind cluster already exists (no create, no delete).
	ReuseCluster bool
}

// Load resolves the suite config from the environment, applying defaults.
func Load() Config {
	registry := shell.Getenv("E2E_REGISTRY", "")
	return Config{
		OteldbSrc:         shell.Getenv("OTELDB_SRC", "/src/oteldb/oteldb"),
		OperatorSrc:       shell.Getenv("OPERATOR_SRC", "/src/oteldb/operator"),
		OteldbImage:       inRegistry(registry, shell.Getenv("OTELDB_IMAGE", "oteldb/oteldb:e2e")),
		OperatorImage:     inRegistry(registry, shell.Getenv("OPERATOR_IMAGE", "oteldb/operator:e2e")),
		Registry:          registry,
		KindCluster:       shell.Getenv("KIND_CLUSTER", "oteldb-e2e"),
		KindConfig:        shell.Getenv("KIND_CONFIG", "kind.yaml"),
		Namespace:         shell.Getenv("E2E_NAMESPACE", "oteldb-e2e"),
		ClusterName:       shell.Getenv("E2E_CLUSTER_NAME", "oteldb"),
		OperatorNamespace: shell.Getenv("OPERATOR_NAMESPACE", "operator-system"),
		SkipBuild:         shell.Truthy("E2E_SKIP_BUILD"),
		KeepCluster:       shell.Truthy("E2E_KEEP_CLUSTER"),
		ReuseCluster:      shell.Truthy("E2E_REUSE_CLUSTER"),
	}
}

// inRegistry qualifies image with the configured registry host. It is a no-op when no registry is
// configured (the default) or when the caller already spelled a registry host into the tag, so an
// explicit OTELDB_IMAGE=some.host/oteldb:tag still wins.
func inRegistry(registry, image string) string {
	if registry == "" || RegistryTagged(image) {
		return image
	}
	return registry + "/" + image
}

// RegistryTagged reports whether image names an explicit registry host, i.e. its first path
// component looks like a host (contains a dot or a port). "oteldb/oteldb:e2e" does not;
// "10.0.0.1:5000/oteldb/oteldb:e2e" does.
func RegistryTagged(image string) bool {
	first, _, ok := strings.Cut(image, "/")
	return ok && (strings.Contains(first, ".") || strings.Contains(first, ":"))
}
