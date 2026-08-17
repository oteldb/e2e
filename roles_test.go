package e2e

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/oteldb/e2e/internal/kubeutil"
	"github.com/oteldb/e2e/internal/otlp"
)

// Role pool ports, as published by the operator's per-pool Services.
//
// The ingest pool folds OTLP/HTTP, Prometheus remote write and its health endpoints onto one
// listener inside the pod (:19291); the Service republishes it as 4318 as well, so an OTLP/HTTP
// client needs no special-casing. gRPC keeps its own listener.
//
// The query pool serves each read API on its own listener and publishes each enabled one. Health
// (13133) is a container port only, so it is not listed here.
const (
	portIngestOTLPGRPC = 4317
	portIngestOTLPHTTP = 4318
	portIngestPromRW   = 19291

	portQueryProm      = 9090
	portQueryLoki      = 3100
	portQueryTempo     = 3200
	portQueryPyroscope = 4040
)

// ingestSelector / querySelector match each pool's pods. The operator selects on name+instance
// only (component is metadata), and each role carries its own binary's name.
func ingestSelector() string {
	return "app.kubernetes.io/name=odbingest,app.kubernetes.io/instance=" + conf.ClusterName
}

func querySelector() string {
	return "app.kubernetes.io/name=odbselect,app.kubernetes.io/instance=" + conf.ClusterName
}

// The disaggregated topology: storage nodes (spec.replicas) plus a stateless odbingest pool
// (spec.ingest) and a stateless odbselect pool (spec.query), each behind its own Service.
//
// The point of the split — and the thing a symmetric-only suite structurally cannot catch — is that
// the process accepting a write and the process answering the read are different processes on
// different pods, sharing nothing but etcd membership and the storage nodes behind them. So every
// spec here writes through one pool's Service and reads through the other's.
var _ = Describe("Role pools", Ordered, func() {
	BeforeAll(func() {
		if !conf.RolePools {
			Skip("role pools disabled; set E2E_ROLE_POOLS=1 (see README for the refs it needs)")
		}
	})

	It("brings up both pools", func() {
		ingest, err := kubeutil.ReadyPodCount(conf.Namespace, ingestSelector())
		Expect(err).NotTo(HaveOccurred())
		Expect(ingest).To(Equal(2), "expected 2 Ready odbingest pods")

		query, err := kubeutil.ReadyPodCount(conf.Namespace, querySelector())
		Expect(err).NotTo(HaveOccurred())
		Expect(query).To(Equal(2), "expected 2 Ready odbselect pods")
	})

	It("keeps the pools off the storage ring", func(ctx SpecContext) {
		// A pool pod that joined the ring would be a correctness bug, not just a topology one: it
		// holds no data, so owning a shard would mean answering for data it does not have. The
		// storage nodes' own view of membership is the authority.
		pods, err := kubeutil.PodNames(conf.Namespace, selector())
		Expect(err).NotTo(HaveOccurred())
		Expect(pods).NotTo(BeEmpty())

		st, err := nodeStorage(ctx, pods[0])
		Expect(err).NotTo(HaveOccurred())
		Expect(st.Engine.Cluster.Members).To(HaveLen(3),
			"the ring has %d members; the ingest/query pools must not join it", len(st.Engine.Cluster.Members))
	})

	It("ingests through the ingest pool and reads back through the query pool", func(ctx SpecContext) {
		runID := "roles-" + randID()

		ingest, stopIngest := ingestEndpoint()
		DeferCleanup(stopIngest)
		clients, stopQuery := queryEndpoints()
		DeferCleanup(stopQuery)

		By("emitting a trace, a log and a metric to the ingest pool's Service")
		traceID, err := ingest.EmitTrace(ctx, "oteldb-e2e-traces", runID)
		Expect(err).NotTo(HaveOccurred(), "Failed to emit trace through the ingest pool")
		Expect(ingest.EmitLog(ctx, "oteldb-e2e-logs", runID)).
			To(Succeed(), "Failed to emit log through the ingest pool")
		Expect(ingest.EmitMetric(ctx, "oteldb-e2e-metrics", runID, 7)).
			To(Succeed(), "Failed to emit metric through the ingest pool")

		By("reading the trace back through the query pool's Tempo API")
		Eventually(func() (bool, error) {
			return clients.TraceExists(ctx, traceID)
		}).Should(BeTrue(), "trace %s written via odbingest is not queryable via odbselect", traceID)

		By("reading the log back through the query pool's Loki API")
		Eventually(func() (bool, error) {
			return clients.LogsContain(ctx, `{service_name="oteldb-e2e-logs"}`, runID)
		}).Should(BeTrue(), "log for run=%s written via odbingest is not queryable via odbselect", runID)

		By("reading the metric back through the query pool's Prometheus API")
		Eventually(func() (bool, error) {
			return clients.SeriesExists(ctx, `{__name__=~"e2e.requests.*"}`)
		}).Should(BeTrue(), "metric written via odbingest is not queryable via odbselect")
	}, SpecTimeout(6*time.Minute))

	It("survives losing an ingest pod and a query pod", func(ctx SpecContext) {
		// The pools are stateless Deployments, so a lost pod costs nothing but capacity. Asserting
		// it is what makes them worth splitting out: the failure domain is meant to be smaller than
		// a storage node's, whose loss the chaos specs handle far more carefully.
		runID := "roles-chaos-" + randID()

		for _, sel := range []string{ingestSelector(), querySelector()} {
			pods, err := kubeutil.PodNames(conf.Namespace, sel)
			Expect(err).NotTo(HaveOccurred())
			Expect(pods).NotTo(BeEmpty())
			Expect(kubeutil.DeletePodNow(conf.Namespace, pods[0])).To(Succeed())
		}

		By("waiting for both pools to become fully Ready again")
		for _, p := range []struct {
			deployment string
			selector   string
		}{
			{conf.ClusterName + "-ingest", ingestSelector()},
			{conf.ClusterName + "-query", querySelector()},
		} {
			Expect(kubeutil.WaitRollout(conf.Namespace, "deployment/"+p.deployment, 5*time.Minute)).
				To(Succeed(), "%s did not roll out again", p.deployment)
			Eventually(func() (int, error) {
				return kubeutil.ReadyPodCount(conf.Namespace, p.selector)
			}, 5*time.Minute, 5*time.Second).Should(Equal(2), "%s did not return to 2 Ready pods", p.deployment)
		}

		By("writing through ingest and reading through query again after the disruption")
		ingest, stopIngest := ingestEndpoint()
		DeferCleanup(stopIngest)
		clients, stopQuery := queryEndpoints()
		DeferCleanup(stopQuery)

		Expect(ingest.EmitLog(ctx, "oteldb-e2e-logs", runID)).To(Succeed())
		Eventually(func() (bool, error) {
			return clients.LogsContain(ctx, `{service_name="oteldb-e2e-logs"}`, runID)
		}).Should(BeTrue(), "the pools did not recover the write-then-read path")
	}, SpecTimeout(15*time.Minute))
})

// ingestEndpoint port-forwards the ingest pool's Service and returns an OTLP/gRPC ingester.
func ingestEndpoint() (*otlp.Ingester, func()) {
	svc := "service/" + conf.ClusterName + "-ingest"
	ports, stop, err := kubeutil.PortForward(conf.Namespace, svc, portIngestOTLPGRPC)
	Expect(err).NotTo(HaveOccurred(), "Failed to port-forward to the ingest pool")
	return otlp.NewIngester(ports[portIngestOTLPGRPC]), stop
}

// queryEndpoints port-forwards the query pool's Service and returns the read-side clients.
func queryEndpoints() (*otlp.Clients, func()) {
	svc := "service/" + conf.ClusterName + "-query"
	ports, stop, err := kubeutil.PortForward(conf.Namespace, svc, portQueryTempo, portQueryLoki, portQueryProm)
	Expect(err).NotTo(HaveOccurred(), "Failed to port-forward to the query pool")
	return otlp.NewClients(ports[portQueryTempo], ports[portQueryLoki], ports[portQueryProm]), stop
}
