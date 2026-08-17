package e2e

import (
	"context"
	"fmt"
	"sort"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/oteldb/e2e/internal/kubeutil"
	"github.com/oteldb/e2e/internal/nodeadmin"
	"github.com/oteldb/e2e/internal/otlp"
)

var idCounter atomic.Int64

// randID returns a short unique id used to tag telemetry so specs don't collide. It combines a
// process-start-relative counter with the current unix time.
func randID() string {
	return fmt.Sprintf("%d-%d", time.Now().Unix(), idCounter.Add(1))
}

// oteldb API ports (must match the operator's exposed container/service ports).
const (
	portOTLPGRPC = 4317
	portProm     = 9090
	portLoki     = 3100
	portTempo    = 3200
)

// nodeAdmin establishes a port-forward to one pod's admin API and returns a client. The admin
// listener is not on the client Service (the operator does not publish it), so this forwards to the
// pod directly — which is the point: the durability specs ask per-node questions.
func nodeAdmin(pod string) *nodeadmin.Client {
	ports, stop, err := kubeutil.PortForward(conf.Namespace, "pod/"+pod, nodeadmin.Port)
	Expect(err).NotTo(HaveOccurred(), "Failed to port-forward to %s admin API", pod)
	DeferCleanup(stop)
	return nodeadmin.NewClient(ports[nodeadmin.Port])
}

// nodeStorage reads one pod's /api/v1/storage. It re-establishes the forward on every call so it
// survives the pod restarts the chaos specs cause.
func nodeStorage(ctx context.Context, pod string) (nodeadmin.Storage, error) {
	ports, stop, err := kubeutil.PortForward(conf.Namespace, "pod/"+pod, nodeadmin.Port)
	if err != nil {
		return nodeadmin.Storage{}, err
	}
	defer stop()
	return nodeadmin.NewClient(ports[nodeadmin.Port]).Storage(ctx)
}

// endpoints establishes a fresh port-forward to the OtelDBCluster's client Service and returns an
// OTLP ingester plus read-side query clients. A cleanup that stops the forward is registered on
// the current spec via DeferCleanup, so callers get a clean forward each time — important after
// chaos, since a Service port-forward binds to a single backing pod.
func endpoints() (*otlp.Ingester, *otlp.Clients) {
	svc := "service/" + conf.ClusterName
	ports, stop, err := kubeutil.PortForward(conf.Namespace, svc,
		portOTLPGRPC, portProm, portLoki, portTempo)
	Expect(err).NotTo(HaveOccurred(), "Failed to port-forward to oteldb")
	DeferCleanup(stop)

	ingest := otlp.NewIngester(ports[portOTLPGRPC])
	clients := otlp.NewClients(ports[portTempo], ports[portLoki], ports[portProm])
	return ingest, clients
}

// signals are the three the suite ingests, named as the admin API reports them.
var signals = []string{"logs", "metrics", "traces"}

// partHolders reports, per signal, which oteldb pods hold at least one *flushed* part for it. Data
// sitting only in a node's in-memory head does not count — that distinction is the whole subject of
// the durability specs, since the ring replicates the head and cluster/partsync replicates parts.
func partHolders(ctx context.Context) (map[string][]string, error) {
	pods, err := kubeutil.PodNames(conf.Namespace, selector())
	if err != nil {
		return nil, err
	}
	out := make(map[string][]string, len(signals))
	for _, pod := range pods {
		st, err := nodeStorage(ctx, pod)
		if err != nil {
			return nil, fmt.Errorf("admin API on %s: %w", pod, err)
		}
		for _, sig := range signals {
			if st.PartsFor(sig) > 0 {
				out[sig] = append(out[sig], pod)
			}
		}
	}
	for sig := range out {
		sort.Strings(out[sig])
	}
	return out, nil
}

// waitReplicatedPart blocks until some signal's flushed parts are held by at least two nodes, and
// returns that signal with its holders.
//
// It deliberately asserts a *state* rather than a change. Part counts are not a monotone counter to
// wait on: a merge folds several parts back into one, so a cluster that has been running for a
// while sits at one part per signal per node and a freshly flushed part can leave the total exactly
// where it was. Waiting for a count to grow passes on a cold cluster and hangs on a warm one, which
// is precisely the kind of run-order dependence this suite must not have.
//
// It also does not care *which* signal gets there first. Only a shard's compaction owner flushes,
// so which signal has durable parts at a given moment is a property of shard placement, not of what
// was ingested — pinning the spec to one signal makes it a placement lottery.
func waitReplicatedPart(ctx context.Context) (signal string, holders []string) {
	Eventually(func() (bool, error) {
		byPod, err := partHolders(ctx)
		if err != nil {
			return false, err
		}
		for _, sig := range signals {
			if len(byPod[sig]) >= 2 {
				signal, holders = sig, byPod[sig]
				return true, nil
			}
		}
		_, _ = fmt.Fprintf(GinkgoWriter, "flushed-part holders so far: %v\n", byPod)
		return false, nil
	}, 4*time.Minute, 5*time.Second).Should(BeTrue(),
		"no signal's flushed parts reached two nodes: at replicationFactor 2 a peer must mirror "+
			"each flushed part (is cluster.private_backend in effect?)")
	return signal, holders
}

// ingestAndVerify pushes a trace, a log and a metric tagged with runID and asserts each is
// queryable back through the Tempo, Loki and Prometheus APIs. Returns once all three are visible.
func ingestAndVerify(ctx context.Context, ingest *otlp.Ingester, clients *otlp.Clients, runID string) {
	By(fmt.Sprintf("ingesting telemetry (run=%s)", runID))
	traceID, err := ingest.EmitTrace(ctx, "oteldb-e2e-traces", runID)
	Expect(err).NotTo(HaveOccurred(), "Failed to emit trace")
	Expect(ingest.EmitLog(ctx, "oteldb-e2e-logs", runID)).To(Succeed(), "Failed to emit log")
	Expect(ingest.EmitMetric(ctx, "oteldb-e2e-metrics", runID, 7)).To(Succeed(), "Failed to emit metric")

	By("querying the trace back via the Tempo API")
	Eventually(func() (bool, error) {
		return clients.TraceExists(ctx, traceID)
	}).Should(BeTrue(), "trace %s not queryable", traceID)

	By("querying the log back via the Loki API")
	Eventually(func() (bool, error) {
		return clients.LogsContain(ctx, `{service_name="oteldb-e2e-logs"}`, runID)
	}).Should(BeTrue(), "log line for run=%s not queryable", runID)

	By("querying the metric back via the Prometheus API")
	// oteldb sanitizes the OTLP name "e2e.requests" to a Prometheus label (dots -> underscores);
	// a "_total" suffix may or may not be appended. Match either form via a regex on __name__.
	Eventually(func() (bool, error) {
		return clients.SeriesExists(ctx, `{__name__=~"e2e.requests.*"}`)
	}).Should(BeTrue(), "metric e2e_requests not queryable")
}
