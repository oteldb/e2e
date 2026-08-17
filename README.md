# oteldb e2e

[![e2e](https://github.com/oteldb/e2e/actions/workflows/e2e.yml/badge.svg)](https://github.com/oteldb/e2e/actions/workflows/e2e.yml)

End-to-end tests for [`oteldb`](../oteldb) driven through the
[`operator`](../operator), running on a real (in-Docker) Kubernetes cluster via
[kind](https://kind.sigs.k8s.io/).

The suite:

1. **Builds from local source (fast path).** Compiles `oteldb` (`./cmd/oteldb`) and the operator
   manager (`./cmd`) on the host — reusing the warm Go build cache — then packages each into a
   minimal image (`fast.Dockerfile`, a single `COPY` layer) and `kind load`s it. A rebuild after a
   local edit to `/src/oteldb/oteldb` is a `go build` + one COPY, not an in-container module
   download and full multi-stage build.
2. **Deploys the operator** (CRDs + controller-manager) via the operator's own Makefile. There are
   no webhooks, so cert-manager is not required.
3. **Brings up a clustered `OtelDBCluster`** — 3 symmetric nodes on the per-node `file` backend
   with `replicationFactor: 2` and `cluster.privateBackend` set, backed by a bring-your-own dev
   etcd (`manifests/etcd-dev.yaml`).
4. **Exercises the normal path**: ingests traces, logs and metrics over OTLP/gRPC and reads each
   back through its native query API (Tempo `/api/traces`, Loki `/loki/api/v1/query_range`,
   Prometheus `/api/v1/query`).
5. **Exercises chaos-injection paths**:
   - **Pod kill** — force-delete a node (its PVC is retained); assert previously-ingested data
     stays queryable (it is restored from the node's own WAL/parts on the PVC), the cluster
     returns to Ready, and fresh telemetry ingests/queries.
   - **Disk loss** — delete a node *and its PVC*; assert the wiped node mirrors its shards back
     from a peer, holds the flushed parts again, and that the pre-disruption data stays queryable
     and new telemetry still ingests across all signals.

6. **Asserts the cluster really is in shared-nothing mode** (`durability_test.go`) — see below.

## Durability on the `file` backend

Each node's `file` backend is its own PVC, which its peers cannot read. Two different mechanisms
cover the two halves of a node's data, and only one of them is on by default:

| what | replicated by | when |
|---|---|---|
| unflushed head | the ring's primary-authoritative write path (`replicationFactor`) | always |
| flushed parts  | `cluster/partsync`, mirroring backend objects over the parts HTTP endpoints | only with `storage.cluster.private_backend` |

`private_backend` is *not* inferable from the backend type — an S3 bucket shared by every node and
a per-node local disk are both legal `backend:` values — so it has to be declared, and the
operator's own default topology (a StatefulSet with a per-pod `ReadWriteOnce` PVC) is exactly the
shared-nothing case that needs it. `manifests/cluster.yaml` sets `spec.cluster.privateBackend: true`
for that reason, and `durability_test.go` asserts the node is actually running that way rather than
trusting the manifest, because the misconfigured shape is invisible from the outside: writes still
reach every replica, and every query is still answered.

**Measured, with `privateBackend` set.** A flushed part lands on `replicationFactor` nodes. Wiping a
node's PVC and letting it return under the same identity restores it from its peers in roughly one
maintenance tick (the tick cadence *is* `spec.engine.flushInterval`, 10s here): the node finds it
owns a shard it has no engine for, `cluster/partsync` mirrors that shard's backend objects from a
peer, and the engine loads them —

```
bootstrap: gained shard with no local engine   shard=default/_s0
bootstrap: shard signal loaded                 shard=default/_s0 signal=log
part_sync: mirrored=1 copied=9 copied_bytes=557
```

That is what the disk-loss chaos spec now asserts. It is a change from what this README used to
claim ("a node returning with an empty disk is not auto-restored from replicas") — that note was
written while the flag was silently off, and it is wrong once the flag is on.

**Measured, without it** (oteldb/oteldb#1262 — the state this suite was previously running in): each
flushed part exists in exactly **one** copy despite `replicationFactor: 2`, and a node that loses
its disk never recovers. It logs

```
bootstrap: gained shard with no local engine   shard=default/_s3
```

once per maintenance tick, forever: the mirror pass is skipped as a no-op for a store the node
believes its peers can already read, so no bucket index ever appears on its disk, so no engine is
ever created, so it keeps rediscovering the same missing shard. The node stays permanently empty.

## Requirements

`docker`, `kind`, `kubectl`, and a Go toolchain — all on `PATH`. The sibling `../oteldb` and
`../operator` source trees must be present (override with env vars below).

The operator must understand `spec.cluster.privateBackend` (oteldb/operator#16). It is not on
`oteldb/operator@main` yet, so against an older operator the run stops at

```
error when creating "manifests/cluster.yaml": OtelDBCluster in version "v1alpha1" cannot be
handled as a OtelDBCluster: strict decoding error: unknown field "spec.cluster.privateBackend"
```

That is the good failure. `durability_test.go` is the backstop for the bad one — an operator that
accepts the field and drops it on the floor would otherwise leave the suite quietly testing a
shared-store cluster that isn't one.

## Running

```bash
make test          # full run: build + fresh kind cluster + all specs + teardown
make test-keep     # same, but leave the cluster up for inspection
make test-fast     # rebuild oteldb from source, reuse an existing cluster (fast iteration)
make test-roles    # full run plus the odbingest/odbselect role pools (see below)
make test-no-build # reuse cluster AND already-loaded images (fastest; just re-run specs)
make cluster       # create the kind cluster only
make clean         # delete the kind cluster
```

Fast local loop while hacking on `/src/oteldb/oteldb`:

```bash
make cluster       # once
make test-fast     # rebuild + reload oteldb, redeploy CR, re-run — repeat on each edit
```

## Configuration (env vars)

| Var | Default | Meaning |
|-----|---------|---------|
| `OTELDB_SRC` | `/src/oteldb/oteldb` | oteldb source tree to build |
| `OPERATOR_SRC` | `/src/oteldb/operator` | operator source tree to build/deploy |
| `OTELDB_REF` | _unset_ | build oteldb from this git ref instead of `OTELDB_SRC` (branch, tag or SHA) |
| `OPERATOR_REF` | _unset_ | build the operator from this git ref instead of `OPERATOR_SRC` |
| `OTELDB_REPO` | `https://github.com/oteldb/oteldb.git` | repo cloned when `OTELDB_REF` is set |
| `OPERATOR_REPO` | `https://github.com/oteldb/operator.git` | repo cloned when `OPERATOR_REF` is set |
| `E2E_SRC_CACHE` | `.e2e-src` | where ref-pinned clones are cached between runs |
| `OTELDB_IMAGE` | `oteldb/oteldb:e2e` | built oteldb image tag (must match `manifests/cluster.yaml` `spec.image`) |
| `OPERATOR_IMAGE` | `oteldb/operator:e2e` | built operator image tag |
| `INGEST_IMAGE` | `oteldb/odbingest:e2e` | built odbingest image tag (must match `manifests/role-pools.yaml`) |
| `QUERY_IMAGE` | `oteldb/odbselect:e2e` | built odbselect image tag (must match `manifests/role-pools.yaml`) |
| `E2E_ROLE_POOLS` | _unset_ | also deploy and exercise the `spec.ingest` / `spec.query` pools |
| `KIND_CLUSTER` | `oteldb-e2e` | kind cluster name |
| `KIND_CONFIG` | `kind.yaml` | kind cluster config |
| `E2E_NAMESPACE` | `oteldb-e2e` | namespace for the cluster + etcd |
| `E2E_CLUSTER_NAME` | `oteldb` | `OtelDBCluster` name |
| `E2E_SKIP_BUILD` | _unset_ | reuse already-loaded images (skip host compile + load) |
| `E2E_REUSE_CLUSTER` | _unset_ | assume the kind cluster already exists (no create/delete) |
| `E2E_KEEP_CLUSTER` | _unset_ | leave the kind cluster running after the suite |

## Role pools (disaggregated topology)

By default the cluster is symmetric: every node ingests, stores and queries. Setting
`E2E_ROLE_POOLS=1` merge-patches `manifests/role-pools.yaml` onto the same CR, adding a stateless
`odbingest` pool (`spec.ingest`) and a stateless `odbselect` pool (`spec.query`), each a Deployment
behind its own Service, each scaling independently of the storage nodes.

`roles_test.go` then writes through the ingest pool's Service and reads back through the query
pool's. That crossing is the whole point of the split and the one thing a symmetric suite cannot
check: with one process doing both, a write-then-read proves nothing about the boundary. It also
asserts the pools stay out of the storage ring — a pool pod that joined it would own shards whose
data it does not have — and that losing a pod from each pool costs only capacity.

The two binaries are built from the same oteldb source tree as `oteldb` itself
(`./cmd/odbingest`, `./cmd/odbselect`), so the fact that neither is in a released image is not a
problem here.

This needs changes that are not on `main` yet — oteldb/operator#14 (`spec.ingest`),
oteldb/operator#15 (`spec.query`, based on #14) and oteldb/oteldb#1266 (`cmd/odbselect`) — plus
oteldb/operator#16 for `spec.cluster.privateBackend`. Point the suite at them with the ref knobs:

```bash
E2E_ROLE_POOLS=1 \
OPERATOR_REF=claude/role-query-group \
OTELDB_REF=claude/1263-odbselect \
make test
```

Once they land, drop the two `*_REF` variables (or set them to `main`) and everything else is
unchanged.

## Layout

```
manifests/
  etcd-dev.yaml     dev etcd (single replica, emptyDir) — bring-your-own coordination
  cluster.yaml      the OtelDBCluster under test (file backend, RF=2, image pinned)
  role-pools.yaml   merge patch adding the odbingest/odbselect pools (E2E_ROLE_POOLS)
fast.Dockerfile     minimal image wrapping a host-built binary (fast rebuild path)
kind.yaml           1 control-plane + 3 workers (room to spread replicas + survive a node loss)
internal/
  cfg/              env-driven suite configuration
  shell/            command execution wrappers (docker/kind/kubectl/go/make)
  build/            fast image path: host go build -> COPY image -> kind load; ref-pinned checkouts
  kubeutil/         kubectl helpers: apply/wait/list/delete + Service port-forward
  otlp/             OTLP/gRPC ingest (traces/logs/metrics) + Tempo/Loki/Prometheus query clients
  nodeadmin/        per-node admin API client (/api/v1/storage): parts, shards, part-sync stats
suite_test.go       Ginkgo bootstrap: kind + build/load + deploy operator + bring up cluster
helpers_test.go     shared port-forward + ingest/verify + flushed-part helpers
normal_test.go      happy-path ingest/query specs
durability_test.go  shared-nothing mode + flushed-part replication specs
chaos_test.go       pod-kill and disk-loss recovery specs
roles_test.go       disaggregated ingest/query pool specs (E2E_ROLE_POOLS)
```
