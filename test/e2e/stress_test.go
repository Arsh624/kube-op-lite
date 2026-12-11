//go:build e2e

package e2e

import (
	"fmt"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gpuv1alpha1 "github.com/Arsh624/kube-op-lite/api/v1alpha1"
)

// Stress: the operator runs 4 reconcile workers (--max-concurrent-reconciles),
// so these specs push it into overlapping reconciles, stale caches and
// optimistic-concurrency conflicts while the race detector watches.
var _ = Describe("Concurrency stress", Label("stress"), func() {
	// parallel runs fn(i) for i in [0,n) at once and fails on any error.
	parallel := func(n int, fn func(i int) error) {
		var wg sync.WaitGroup
		errs := make([]error, n)
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				errs[i] = fn(i)
			}(i)
		}
		wg.Wait()
		for _, err := range errs {
			Expect(err).NotTo(HaveOccurred())
		}
	}

	It("converges 50 workloads created at once, then tears them all down", func() {
		const n = 50
		name := func(i int) string { return fmt.Sprintf("swarm-%d", i) }
		for i := 0; i < n; i++ {
			DeferCleanup(deleteAndWait, name(i))
		}
		start := time.Now()
		parallel(n, func(i int) error {
			return k8s.Create(ctx, newWorkload(name(i), 1, 0, gpuv1alpha1.PriorityLow))
		})
		for i := 0; i < n; i++ {
			waitRunning(name(i), 1)
		}
		record("50 workloads created -> all Running", time.Since(start))

		start = time.Now()
		parallel(n, func(i int) error { return k8s.Delete(ctx, newWorkload(name(i), 1, 0, "")) })
		for i := 0; i < n; i++ {
			deleteAndWait(name(i))
		}
		record("50 workloads deleted -> all gone", time.Since(start))
	})

	It("settles on the last spec when replicas are edited during reconciles", func() {
		create("churn", 1, 0, gpuv1alpha1.PriorityLow)
		for _, r := range []int32{3, 1, 4, 2, 5, 1, 3} {
			update("churn", func(wl *gpuv1alpha1.GpuWorkload) { wl.Spec.Replicas = r })
			time.Sleep(150 * time.Millisecond)
		}
		waitRunning("churn", 3)
		Eventually(func(g Gomega) {
			wl := get("churn")
			c := meta.FindStatusCondition(wl.Status.Conditions, "Available")
			g.Expect(c).NotTo(BeNil())
			g.Expect(c.ObservedGeneration).To(Equal(wl.Generation))
			g.Expect(*deployment("churn").Spec.Replicas).To(Equal(int32(3)))
		}).Should(Succeed())
	})

	It("leaves no orphans when workloads are deleted mid-provisioning", func() {
		const n = 10
		name := func(i int) string { return fmt.Sprintf("flash-%d", i) }
		parallel(n, func(i int) error {
			if err := k8s.Create(ctx, newWorkload(name(i), 2, 0, gpuv1alpha1.PriorityLow)); err != nil {
				return err
			}
			return k8s.Delete(ctx, newWorkload(name(i), 1, 0, ""))
		})
		for i := 0; i < n; i++ {
			deleteAndWait(name(i))
		}
		Eventually(func(g Gomega) {
			var deps appsv1.DeploymentList
			var svcs corev1.ServiceList
			sel := client.MatchingLabels{"app.kubernetes.io/managed-by": "kube-op-lite"}
			g.Expect(k8s.List(ctx, &deps, client.InNamespace(ns), sel)).To(Succeed())
			g.Expect(k8s.List(ctx, &svcs, client.InNamespace(ns), sel)).To(Succeed())
			for _, d := range deps.Items {
				g.Expect(d.Name).NotTo(HavePrefix("flash-"))
			}
			for _, s := range svcs.Items {
				g.Expect(s.Name).NotTo(HavePrefix("flash-"))
			}
		}).Should(Succeed())
	})

	It("never over-commits GPUs when equal-priority workloads race for them", func() {
		const n = 4 // 4 x 2 GPUs wanted, 4 exist: exactly 2 can run
		name := func(i int) string { return fmt.Sprintf("contend-%d", i) }
		for i := 0; i < n; i++ {
			DeferCleanup(deleteAndWait, name(i))
		}
		parallel(n, func(i int) error {
			return k8s.Create(ctx, newWorkload(name(i), 1, 2, gpuv1alpha1.PriorityMedium))
		})
		Eventually(func(g Gomega) {
			running, pending := 0, 0
			for i := 0; i < n; i++ {
				wl := get(name(i))
				switch {
				case wl.Status.Phase == gpuv1alpha1.PhaseRunning:
					running++
				case meta.IsStatusConditionTrue(wl.Status.Conditions, "GpuUnschedulable"):
					pending++
				}
			}
			g.Expect(running).To(Equal(2))
			g.Expect(pending).To(Equal(2))
		}).Should(Succeed())
		Consistently(func() int {
			held := 0
			for i := 0; i < n; i++ {
				held += int(get(name(i)).Status.AvailableReplicas) * 2
			}
			return held
		}, 5*time.Second, time.Second).Should(BeNumerically("<=", 4))
	})

	It("keeps status consistent with its spec after all the churn", func() {
		var list gpuv1alpha1.GpuWorkloadList
		Expect(k8s.List(ctx, &list, client.InNamespace(ns))).To(Succeed())
		for _, wl := range list.Items {
			Expect(wl.Status.AvailableReplicas).To(BeNumerically("<=", wl.Spec.Replicas), wl.Name)
		}
	})
})
