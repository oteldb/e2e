package e2e

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/oteldb/e2e/internal/kubeutil"
)

// Chaos-injection paths. The cluster runs the per-node file backend with replicationFactor 2, so
// losing one node (pod, or pod + its disk) must not lose data or availability: a surviving replica
// holds a copy, and the StatefulSet reschedules the lost node, which re-joins the ring and
// re-replicates. Each spec ingests its own uniquely-tagged telemetry so it is order-independent.
var _ = Describe("Chaos", func() {
	// waitClusterHealthy blocks until all 3 replicas are Ready again and the CR reports Ready.
	waitClusterHealthy := func() {
		By("waiting for the StatefulSet to become fully Ready again")
		Eventually(func() (int, error) {
			return kubeutil.ReadyPodCount(conf.Namespace, selector())
		}, 5*time.Minute, 5*time.Second).Should(Equal(3), "cluster did not return to 3 Ready replicas")

		By("waiting for the OtelDBCluster to report Ready again")
		Eventually(func() (string, error) {
			return kubeutil.ClusterPhase(conf.Namespace, conf.ClusterName)
		}, 3*time.Minute, 3*time.Second).Should(Equal("Ready"))
	}

	It("survives an abrupt pod kill without losing data or availability", func(ctx SpecContext) {
		runID := "chaos-kill-" + randID()

		By("ingesting telemetry before the disruption")
		ingest, clients := endpoints()
		ingestAndVerify(ctx, ingest, clients, runID)

		By("force-deleting one oteldb pod")
		pods, err := kubeutil.PodNames(conf.Namespace, selector())
		Expect(err).NotTo(HaveOccurred())
		Expect(pods).To(HaveLen(3))
		victim := pods[0]
		Expect(kubeutil.DeletePodNow(conf.Namespace, victim)).To(Succeed())

		By("verifying the cluster still serves the previously-ingested data during recovery")
		// The client Service routes only to Ready pods; a fresh port-forward lands on a survivor.
		_, survivorClients := endpoints()
		Eventually(func() (bool, error) {
			return survivorClients.LogsContain(ctx, `{service_name="oteldb-e2e-logs"}`, runID)
		}).Should(BeTrue(), "data ingested before the kill became unqueryable")

		waitClusterHealthy()

		By("ingesting and querying fresh telemetry after recovery")
		ingest2, clients2 := endpoints()
		ingestAndVerify(ctx, ingest2, clients2, runID+"-after")
	})

	// Disk loss (a node's local PersistentVolume is wiped) vs. pod loss (above) exercises a
	// different guarantee: the returning node has its identity but none of its data, so nothing on
	// its own disk can restore it. In shared-nothing mode it is restored from its peers instead —
	// the node discovers it owns a shard it has no engine for, mirrors that shard's backend objects
	// from a peer over the parts endpoints (cluster/partsync), and loads them. The pass runs on the
	// engine's maintenance tick, whose cadence is spec.engine.flushInterval (10s here), so recovery
	// is a tick or two, not a query-window wait.
	//
	// This works only because spec.cluster.privateBackend is set (see durability_test.go). Without
	// it the node loops "gained shard with no local engine" at the maintenance cadence forever: the
	// sync is skipped as a no-op for a supposedly-shared store, so no bucket index ever appears
	// locally, so no engine is ever created, so the node stays permanently empty.
	It("restores a node's shards from its peers after it loses its local disk (PVC)", func(ctx SpecContext) {
		runID := "chaos-disk-" + randID()

		By("establishing a baseline before the disruption")
		ingest, clients := endpoints()
		ingestAndVerify(ctx, ingest, clients, runID)

		By("waiting for a flushed, already-mirrored part to exist")
		// Only flushed parts can be mirrored — the head is the ring's business, not partsync's — so
		// there must be something on the victim's disk worth recovering, and a peer copy to recover
		// it from. Waiting for both makes the wipe a test of restoration rather than of luck.
		signal, holders := waitReplicatedPart(ctx)

		By(fmt.Sprintf("deleting a pod holding flushed %s parts, together with its PersistentVolumeClaim", signal))
		victim := holders[0]
		// The per-pod PVC is named "<dataVolume>-<pod>" == "data-<pod>" (StatefulSet convention).
		// Mark the PVC for deletion first (non-blocking; it is pinned by the running pod's
		// pvc-protection finalizer), then force-delete the pod so the finalizer clears and the
		// StatefulSet re-provisions a fresh, empty PVC.
		Expect(kubeutil.DeletePVC(conf.Namespace, "data-"+victim)).To(Succeed())
		Expect(kubeutil.DeletePodNow(conf.Namespace, victim)).To(Succeed())

		waitClusterHealthy()

		By("verifying the wiped node mirrors its shards back from a peer")
		Eventually(func(ctx SpecContext) (int64, error) {
			st, err := nodeStorage(ctx, victim)
			if err != nil {
				return 0, err
			}
			if st.Engine.Cluster.PartSync == nil {
				return 0, fmt.Errorf("%s reports no part-sync stats (private_backend not in effect)", victim)
			}
			return st.Engine.Cluster.PartSync.Mirrored, nil
		}).WithContext(ctx).WithTimeout(4*time.Minute).WithPolling(5*time.Second).
			Should(BeNumerically(">", 0), "%s never mirrored a peer's parts after losing its disk", victim)

		By(fmt.Sprintf("verifying the wiped node holds flushed %s parts again", signal))
		Eventually(func(ctx SpecContext) (int64, error) {
			st, err := nodeStorage(ctx, victim)
			if err != nil {
				return 0, err
			}
			return st.PartsFor(signal), nil
		}).WithContext(ctx).WithTimeout(4*time.Minute).WithPolling(5*time.Second).
			Should(BeNumerically(">", 0), "%s did not get its %s parts back from its peers", victim, signal)

		By("verifying the pre-disruption telemetry is still queryable")
		_, clientsAfter := endpoints()
		Eventually(func() (bool, error) {
			return clientsAfter.LogsContain(ctx, `{service_name="oteldb-e2e-logs"}`, runID)
		}).Should(BeTrue(), "data ingested before the disk loss became unqueryable")

		By("verifying the recovered cluster accepts and serves new telemetry across all signals")
		ingest2, clients2 := endpoints()
		ingestAndVerify(ctx, ingest2, clients2, runID+"-after")
	}, SpecTimeout(15*time.Minute))
})
