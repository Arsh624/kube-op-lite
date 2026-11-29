//go:build e2e

package e2e

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	gpuv1alpha1 "github.com/Arsh624/kube-op-lite/api/v1alpha1"
)

var _ = Describe("Admission", func() {
	It("rejects more than 8 GPUs per pod", func() {
		Expect(k8s.Create(ctx, newWorkload("adm-gpus", 1, 9, gpuv1alpha1.PriorityLow))).NotTo(Succeed())
	})

	It("rejects zero replicas", func() {
		Expect(k8s.Create(ctx, newWorkload("adm-replicas", 0, 0, gpuv1alpha1.PriorityLow))).NotTo(Succeed())
	})

	It("rejects an empty image", func() {
		wl := newWorkload("adm-image", 1, 0, gpuv1alpha1.PriorityLow)
		wl.Spec.Image = ""
		Expect(k8s.Create(ctx, wl)).NotTo(Succeed())
	})

	It("defaults a missing priority to medium", func() {
		create("adm-default", 1, 0, "")
		Expect(get("adm-default").Spec.Priority).To(Equal(gpuv1alpha1.PriorityMedium))
		Eventually(func() string {
			return deployment("adm-default").Spec.Template.Spec.PriorityClassName
		}).Should(Equal("kube-op-lite-medium"))
	})
})
