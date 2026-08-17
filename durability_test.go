package e2e

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/oteldb/e2e/internal/kubeutil"
)

// The cluster runs shared-nothing: each node's `file` backend is its own PVC, which its peers
// cannot read. Replication of the *unflushed head* is the ring's job and happens either way, but
// replication of *flushed parts* is cluster/partsync's, and partsync only runs when the node is
// told its backend is private (`storage.cluster.private_backend`, oteldb/oteldb#1264).
//
// Nothing about the misconfigured shape looks broken from the outside: writes still reach every
// replica through the primary-authoritative path and every query is answered. It only shows up as
// each flushed part existing in exactly one copy at replicationFactor 2, and as a node that lost
// its disk never getting the data back (see chaos_test.go). So the suite asserts the mode directly
// rather than inferring it, and asserts the RF copy count it is supposed to buy.
var _ = Describe("Shared-nothing durability", func() {
	It("runs every node with cluster.private_backend enabled", func(ctx SpecContext) {
		pods, err := kubeutil.PodNames(conf.Namespace, selector())
		Expect(err).NotTo(HaveOccurred())
		Expect(pods).To(HaveLen(3))

		for _, pod := range pods {
			st, err := nodeStorage(ctx, pod)
			Expect(err).NotTo(HaveOccurred(), "admin API on %s", pod)
			Expect(st.StorageEnabled).To(BeTrue(), "%s is not serving from the storage engine", pod)
			// part_sync is reported only by a node running in shared-nothing mode: the stats live on
			// the part mirror, which is not constructed otherwise. A nil here means the rendered
			// config lacks storage.cluster.private_backend — i.e. the operator dropped or never
			// rendered spec.cluster.privateBackend, and flushed parts are not being replicated.
			Expect(st.Engine.Cluster.PartSync).NotTo(BeNil(),
				"%s reports no part-sync stats: it believes its backend is shared, so cluster/partsync "+
					"is not running and flushed parts are not replicated node-to-node "+
					"(is spec.cluster.privateBackend supported by the deployed operator?)", pod)
		}
	})

	It("replicates a flushed part to replicationFactor nodes", func(ctx SpecContext) {
		runID := "durability-" + randID()
		ingest, _ := endpoints()
		Expect(ingest.EmitLog(ctx, "oteldb-e2e-logs", runID)).To(Succeed())
		Expect(ingest.EmitMetric(ctx, "oteldb-e2e-metrics", runID, 3)).To(Succeed())
		_, err := ingest.EmitTrace(ctx, "oteldb-e2e-traces", runID)
		Expect(err).NotTo(HaveOccurred())

		By("waiting for a flushed part to be mirrored onto a second node")
		signal, holders := waitReplicatedPart(ctx)
		_, _ = fmt.Fprintf(GinkgoWriter, "%s parts are held by %v\n", signal, holders)

		// Without the mirror the owner is the only holder, and that is invisible from every API the
		// cluster exposes — the read path answers from whichever owner has the data.
		Expect(len(holders)).To(BeNumerically(">=", 2))
	}, SpecTimeout(8*time.Minute))
})
