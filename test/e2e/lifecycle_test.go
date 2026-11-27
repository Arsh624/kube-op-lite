//go:build e2e

package e2e

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gpuv1alpha1 "github.com/Arsh624/kube-op-lite/api/v1alpha1"
)

var _ = Describe("Lifecycle", func() {
	It("provisions an owned Deployment and Service and reaches Running", func() {
		create("lc-provision", 2, 0, gpuv1alpha1.PriorityMedium)
		waitRunning("lc-provision", 2)

		Expect(deployment("lc-provision").OwnerReferences[0].Kind).To(Equal("GpuWorkload"))
		svc := &corev1.Service{}
		Expect(k8s.Get(ctx, key("lc-provision"), svc)).To(Succeed())
		Expect(svc.OwnerReferences[0].Name).To(Equal("lc-provision"))
	})

	It("routes the Service to every ready pod", func() {
		create("lc-endpoints", 3, 0, gpuv1alpha1.PriorityMedium)
		waitRunning("lc-endpoints", 3)

		Eventually(func() int {
			var slices discoveryv1.EndpointSliceList
			Expect(k8s.List(ctx, &slices, client.InNamespace(ns),
				client.MatchingLabels{discoveryv1.LabelServiceName: "lc-endpoints"})).To(Succeed())
			ready := 0
			for _, s := range slices.Items {
				for _, e := range s.Endpoints {
					if e.Conditions.Ready != nil && *e.Conditions.Ready {
						ready++
					}
				}
			}
			return ready
		}).Should(Equal(3))
	})

	It("scales up when spec.replicas grows", func() {
		create("lc-scale-up", 1, 0, gpuv1alpha1.PriorityMedium)
		waitRunning("lc-scale-up", 1)
		update("lc-scale-up", func(wl *gpuv1alpha1.GpuWorkload) { wl.Spec.Replicas = 3 })
		waitRunning("lc-scale-up", 3)
	})

	It("scales down when spec.replicas shrinks", func() {
		create("lc-scale-down", 3, 0, gpuv1alpha1.PriorityMedium)
		waitRunning("lc-scale-down", 3)
		update("lc-scale-down", func(wl *gpuv1alpha1.GpuWorkload) { wl.Spec.Replicas = 1 })
		waitRunning("lc-scale-down", 1)
		Eventually(func() int { return len(pods("lc-scale-down")) }).Should(Equal(1))
	})

	It("rolls out a new image on upgrade", func() {
		create("lc-upgrade", 2, 0, gpuv1alpha1.PriorityMedium)
		waitRunning("lc-upgrade", 2)
		update("lc-upgrade", func(wl *gpuv1alpha1.GpuWorkload) { wl.Spec.Image = "nginx:1.27-alpine" })

		Eventually(func(g Gomega) {
			ps := pods("lc-upgrade")
			g.Expect(ps).To(HaveLen(2))
			for _, p := range ps {
				g.Expect(p.Spec.Containers[0].Image).To(Equal("nginx:1.27-alpine"))
				g.Expect(p.DeletionTimestamp).To(BeNil())
			}
		}).Should(Succeed())
		waitRunning("lc-upgrade", 2)
	})

	It("drains on delete and garbage-collects its children", func() {
		create("lc-delete", 2, 0, gpuv1alpha1.PriorityMedium)
		waitRunning("lc-delete", 2)

		deleteAndWait("lc-delete")
		Eventually(func() bool {
			return apierrors.IsNotFound(k8s.Get(ctx, key("lc-delete"), &appsv1.Deployment{}))
		}).Should(BeTrue())
		Eventually(func() bool {
			return apierrors.IsNotFound(k8s.Get(ctx, key("lc-delete"), &corev1.Service{}))
		}).Should(BeTrue())
	})
})
