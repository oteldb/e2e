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
   with `replicationFactor: 2`, backed by a bring-your-own dev etcd (`manifests/etcd-dev.yaml`).
4. **Exercises the normal path**: ingests traces, logs and metrics over OTLP/gRPC and reads each
   back through its native query API (Tempo `/api/traces`, Loki `/loki/api/v1/query_range`,
   Prometheus `/api/v1/query`).
5. **Exercises chaos-injection paths**:
   - **Pod kill** — force-delete a node (its PVC is retained); assert previously-ingested data
     stays queryable (it is restored from the node's own WAL/parts on the PVC), the cluster
     returns to Ready, and fresh telemetry ingests/queries.
   - **Disk loss** — delete a node *and its PVC*; assert the cluster self-heals (the wiped node
     rejoins with a fresh PVC and the cluster returns to Ready) and stays available (new telemetry
     ingests/queries across all signals).

   > **Durability note.** With the per-node `file` backend, a node's data lives on its own PVC
   > (WAL + parts). RF replication and read fan-out provide write-durability and availability while
   > a peer is transiently down, but reads are primary-authoritative: a node returning under the
   > same identity with an *empty* disk is not auto-restored from replicas within the query window.
   > That disaster-recovery case is what the shared S3 backend addresses — which is intentionally
   > **out of scope here** (file backend only). So the disk-loss spec asserts self-healing +
   > availability, not recovery of the wiped node's historical data.

## Requirements

`docker`, `kind`, `kubectl`, and a Go toolchain — all on `PATH`. The sibling `../oteldb` and
`../operator` source trees must be present (override with env vars below).

## Running

```bash
make test          # full run: build + fresh kind cluster + all specs + teardown
make test-keep     # same, but leave the cluster up for inspection
make test-fast     # rebuild oteldb from source, reuse an existing cluster (fast iteration)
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
| `OTELDB_IMAGE` | `oteldb/oteldb:e2e` | built oteldb image tag (must match `manifests/cluster.yaml` `spec.image`) |
| `OPERATOR_IMAGE` | `oteldb/operator:e2e` | built operator image tag |
| `KIND_CLUSTER` | `oteldb-e2e` | kind cluster name |
| `KIND_CONFIG` | `kind.yaml` | kind cluster config |
| `E2E_NAMESPACE` | `oteldb-e2e` | namespace for the cluster + etcd |
| `E2E_CLUSTER_NAME` | `oteldb` | `OtelDBCluster` name |
| `E2E_SKIP_BUILD` | _unset_ | reuse already-loaded images (skip host compile + load) |
| `E2E_REUSE_CLUSTER` | _unset_ | assume the kind cluster already exists (no create/delete) |
| `E2E_KEEP_CLUSTER` | _unset_ | leave the kind cluster running after the suite |
| `E2E_REGISTRY` | _unset_ | `host:port` of a plain-HTTP registry to push built images to and mirror upstream pulls through (see below) |

## Using a local registry (optional)

By default the suite side-loads the images it builds with `kind load` and the nodes pull
everything else — the kind node image, the dev etcd, the operator's dependencies — straight from
upstream. Set `E2E_REGISTRY=host:port` and both change: built images are `docker push`ed there and
pulled back by the nodes, and the nodes' containerd mirrors `docker.io`, `ghcr.io`, `quay.io` and
`registry.k8s.io` through the same host. This is worth it on a machine that already runs a
pull-through cache, and useless otherwise — hence off by default.

```bash
E2E_REGISTRY=10.0.0.1:5000 make test
```

The registry is assumed to speak plain HTTP, so the host must also be in the *host* docker daemon's
`insecure-registries` for the push (and for kind's own node-image pull) to work.

`internal/registry` writes one `hosts.toml` per registry into `/etc/containerd/certs.d` on each
node — the directory `kind.yaml`'s `containerdConfigPatches` selects. That file is modelled on the
config running on a real cluster ([`tdakkota/nixfra`][nixfra],
`modules/registry-mirrors.nix`) rather than invented, because three of its properties are easy to
get wrong and expensive to debug:

1. **`docker.io`'s upstream must be `https://registry-1.docker.io`, not `https://docker.io`.**
   The latter is a website. containerd follows the fallback, gets HTML back, and caches it in the
   content store as if it were a manifest; every later pull of that image fails with
   `unexpected media type text/html for sha256:...`, and it stays broken across containerd restarts
   until the poisoned blob is evicted by hand:

   ```bash
   docker exec <node> ctr -n k8s.io content rm sha256:<digest>
   ```

2. **`override_path = true` is required.** The mirror is addressed as `<registry>/v2/<domain>`.
   Without it containerd appends its own `/v2/<repo>` to that path and requests
   `.../v2/docker.io/v2/library/alpine/manifests/3.21`, which 404s.

3. **A pull-through mirror may re-digest what it caches.** Zot serves an `alpine` index digest that
   differs from Docker Hub's, so a pull pinned to an upstream *digest* rather than a tag cannot be
   satisfied from the mirror. Nothing to configure here — just do not expect digest pinning to
   survive a mirror.

[nixfra]: https://github.com/tdakkota/nixfra

## Layout

```
manifests/
  etcd-dev.yaml     dev etcd (single replica, emptyDir) — bring-your-own coordination
  cluster.yaml      the OtelDBCluster under test (file backend, RF=2, image pinned)
fast.Dockerfile     minimal image wrapping a host-built binary (fast rebuild path)
kind.yaml           1 control-plane + 3 workers (room to spread replicas + survive a node loss)
internal/
  cfg/              env-driven suite configuration
  registry/         optional local-registry mirror config for the kind nodes
  shell/            command execution wrappers (docker/kind/kubectl/go/make)
  build/            fast image path: host go build -> COPY image -> kind load
  kubeutil/         kubectl helpers: apply/wait/list/delete + Service port-forward
  otlp/             OTLP/gRPC ingest (traces/logs/metrics) + Tempo/Loki/Prometheus query clients
suite_test.go       Ginkgo bootstrap: kind + build/load + deploy operator + bring up cluster
helpers_test.go     shared port-forward + ingest/verify helpers
normal_test.go      happy-path ingest/query specs
chaos_test.go       pod-kill and disk-loss recovery specs
```
