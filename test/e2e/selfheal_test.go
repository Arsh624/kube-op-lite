//go:build e2e

package e2e

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	gpuv1alpha1 "github.com/Arsh624/kube-op-lite/api/v1alpha1"
)

// Self-heal: GPU pods fail. Timings run from the failure until the
// GpuWorkload's own status reports Running with every replica back.
var _ = Describe("Self-healing", func() {
	// killAndRecover deletes the given pods and waits until all replacements
	// are up and the operator's status has caught up.
	killAndRecover := func(name string, replicas int32, victims []corev1.Pod, label string) {
		gone := map[types.UID]bool{}
		start := time.Now()
		for i := range victims {
			gone[victims[i].UID] = true
			Expect(k8s.Delete(ctx, &victims[i])).To(Succeed())
		}
		Eventually(func(g Gomega) {
			ps := pods(name)
			ready := 0
			for _, p := range ps {
				g.Expect(gone[p.UID]).To(BeFalse())
				for _, c := range p.Status.Conditions {
					if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
						ready++
					}
				}
			}
			g.Expect(ready).To(Equal(int(replicas)))
			wl := get(name)
			g.Expect(wl.Status.Phase).To(Equal(gpuv1alpha1.PhaseRunning))
			g.Expect(wl.Status.AvailableReplicas).To(Equal(replicas))
		}).Should(Succeed())
		record(label, time.Since(start))
	}

	It("recovers from a single failed GPU pod", func() {
		create("heal-one", 2, 1, gpuv1alpha1.PriorityMedium)
		waitRunning("heal-one", 2)
		killAndRecover("heal-one", 2, pods("heal-one")[:1], "1 GPU pod failed -> Running")
	})

	It("recovers when every GPU pod fails at once", func() {
		create("heal-all", 2, 1, gpuv1alpha1.PriorityMedium)
		waitRunning("heal-all", 2)
		killAndRecover("heal-all", 2, pods("heal-all"), "all GPU pods failed -> Running")
	})

	It("converges after repeated failures", func() {
		create("heal-repeat", 2, 1, gpuv1alpha1.PriorityMedium)
		waitRunning("heal-repeat", 2)
		for i := 0; i < 3; i++ {
			killAndRecover("heal-repeat", 2, pods("heal-repeat")[:1], "repeated GPU pod failure -> Running")
		}
	})
})
