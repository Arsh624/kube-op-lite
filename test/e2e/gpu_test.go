//go:build e2e

package e2e

import (
	"fmt"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	schedulingv1 "k8s.io/api/scheduling/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"

	gpuv1alpha1 "github.com/Arsh624/kube-op-lite/api/v1alpha1"
)

// These specs assume one node advertising 4 nvidia.com/gpu (make kind-gpus)
// and that no other spec holds GPUs, which deleteAndWait guarantees.
var _ = Describe("GPU scheduling", func() {
	It("requests nvidia.com/gpu and a matching PriorityClass", func() {
		create("gpu-request", 1, 2, gpuv1alpha1.PriorityHigh)
		waitRunning("gpu-request", 1)

		p := pods("gpu-request")[0]
		limit := p.Spec.Containers[0].Resources.Limits["nvidia.com/gpu"]
		Expect(limit.Value()).To(Equal(int64(2)))
		Expect(p.Spec.PriorityClassName).To(Equal("kube-op-lite-high"))
		pc := &schedulingv1.PriorityClass{}
		Expect(k8s.Get(ctx, types.NamespacedName{Name: "kube-op-lite-high"}, pc)).To(Succeed())
		Expect(pc.Value).To(Equal(int32(100000)))
	})

	It("reports GpuUnschedulable when the cluster is out of GPUs", func() {
		create("gpu-over", 3, 2, gpuv1alpha1.PriorityMedium) // 6 GPUs wanted, 4 exist
		Eventually(func(g Gomega) {
			wl := get("gpu-over")
			c := meta.FindStatusCondition(wl.Status.Conditions, "GpuUnschedulable")
			g.Expect(c).NotTo(BeNil())
			g.Expect(string(c.Status)).To(Equal("True"))
			g.Expect(c.Message).To(ContainSubstring("nvidia.com/gpu"))
			g.Expect(wl.Status.Phase).To(Equal(gpuv1alpha1.PhasePending))
			g.Expect(wl.Status.AvailableReplicas).To(Equal(int32(2)))
		}).Should(Succeed())
	})

	It("preempts low-priority pods for a high-priority workload", func() {
		create("gpu-low", 2, 2, gpuv1alpha1.PriorityLow) // takes all 4 GPUs
		waitRunning("gpu-low", 2)

		create("gpu-high", 1, 2, gpuv1alpha1.PriorityHigh)
		waitRunning("gpu-high", 1)
		waitPhase("gpu-low", gpuv1alpha1.PhasePending)
		Expect(meta.IsStatusConditionTrue(get("gpu-low").Status.Conditions, "GpuUnschedulable")).To(BeTrue())
	})

	It("lets the preempted workload recover once GPUs free up", func() {
		create("gpu-victim", 2, 2, gpuv1alpha1.PriorityLow)
		waitRunning("gpu-victim", 2)
		create("gpu-urgent", 1, 2, gpuv1alpha1.PriorityHigh)
		waitPhase("gpu-victim", gpuv1alpha1.PhasePending)

		deleteAndWait("gpu-urgent")
		waitRunning("gpu-victim", 2)
		Expect(meta.IsStatusConditionTrue(get("gpu-victim").Status.Conditions, "GpuUnschedulable")).To(BeFalse())
	})

	It("reconciles 10 concurrent workloads without conflicts leaking", func() {
		const n = 10
		var wg sync.WaitGroup
		errs := make([]error, n)
		for i := 0; i < n; i++ {
			name := fmt.Sprintf("burst-%d", i)
			DeferCleanup(func() { deleteAndWait(name) })
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				errs[i] = k8s.Create(ctx, newWorkload(name, 1, 0, gpuv1alpha1.PriorityLow))
			}(i)
		}
		wg.Wait()
		for _, err := range errs {
			Expect(err).NotTo(HaveOccurred())
		}
		for i := 0; i < n; i++ {
			waitRunning(fmt.Sprintf("burst-%d", i), 1)
		}
	})
})
