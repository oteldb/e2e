// Package cfg centralizes the environment-driven knobs for the e2e suite so the fast local
// iteration path (rebuild oteldb from /src/oteldb/oteldb, reload into kind, redeploy) is a matter
// of a couple of env vars rather than code edits.
package cfg

import "github.com/oteldb/e2e/internal/shell"

// Config holds the resolved suite configuration.
type Config struct {
	// OteldbSrc is the local oteldb server source tree that the fast build path compiles.
	OteldbSrc string
	// OperatorSrc is the local operator source tree (Makefile-driven deploy).
	OperatorSrc string

	// OteldbRepo / OteldbRef and OperatorRepo / OperatorRef pin a sibling repo to a git ref
	// instead of the local working tree. A non-empty ref makes the suite clone the repo into
	// SrcCache and build that ref, so it can run against an unmerged branch before it lands and
	// against "main" after, without editing anyone's checkout. Empty ref = use the local tree.
	OteldbRepo   string
	OteldbRef    string
	OperatorRepo string
	OperatorRef  string
	// SrcCache is where ref-pinned clones live, reused across runs.
	SrcCache string

	// OteldbImage / OperatorImage are the locally built, kind-loaded image tags. They MUST match
	// spec.image in manifests/cluster.yaml (oteldb) and the operator deploy IMG respectively.
	OteldbImage   string
	OperatorImage string
	// IngestImage / QueryImage are the odbingest and odbselect images for the role pools. They
	// MUST match spec.ingest.image / spec.query.image in manifests/cluster.yaml. They are separate
	// binaries, so they cannot share the oteldb image the fast build path produces.
	IngestImage string
	QueryImage  string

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
	// RolePools deploys and exercises the disaggregated topology: storage nodes plus an odbingest
	// pool and an odbselect pool (spec.ingest / spec.query). Off by default until the operator and
	// oteldb changes it needs are on main; see README.
	RolePools bool
}

// Load resolves the suite config from the environment, applying defaults.
func Load() Config {
	return Config{
		OteldbSrc:         shell.Getenv("OTELDB_SRC", "/src/oteldb/oteldb"),
		OperatorSrc:       shell.Getenv("OPERATOR_SRC", "/src/oteldb/operator"),
		OteldbRepo:        shell.Getenv("OTELDB_REPO", "https://github.com/oteldb/oteldb.git"),
		OteldbRef:         shell.Getenv("OTELDB_REF", ""),
		OperatorRepo:      shell.Getenv("OPERATOR_REPO", "https://github.com/oteldb/operator.git"),
		OperatorRef:       shell.Getenv("OPERATOR_REF", ""),
		SrcCache:          shell.Getenv("E2E_SRC_CACHE", ".e2e-src"),
		OteldbImage:       shell.Getenv("OTELDB_IMAGE", "oteldb/oteldb:e2e"),
		OperatorImage:     shell.Getenv("OPERATOR_IMAGE", "oteldb/operator:e2e"),
		IngestImage:       shell.Getenv("INGEST_IMAGE", "oteldb/odbingest:e2e"),
		QueryImage:        shell.Getenv("QUERY_IMAGE", "oteldb/odbselect:e2e"),
		KindCluster:       shell.Getenv("KIND_CLUSTER", "oteldb-e2e"),
		KindConfig:        shell.Getenv("KIND_CONFIG", "kind.yaml"),
		Namespace:         shell.Getenv("E2E_NAMESPACE", "oteldb-e2e"),
		ClusterName:       shell.Getenv("E2E_CLUSTER_NAME", "oteldb"),
		OperatorNamespace: shell.Getenv("OPERATOR_NAMESPACE", "operator-system"),
		SkipBuild:         shell.Truthy("E2E_SKIP_BUILD"),
		KeepCluster:       shell.Truthy("E2E_KEEP_CLUSTER"),
		ReuseCluster:      shell.Truthy("E2E_REUSE_CLUSTER"),
		RolePools:         shell.Truthy("E2E_ROLE_POOLS"),
	}
}
