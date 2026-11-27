//go:build e2e

package e2e

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gpuv1alpha1 "github.com/Arsh624/kube-op-lite/api/v1alpha1"
)

// Drift: someone changes a child object by hand. The reconcile loop must put
// it back to what the GpuWorkload declares.
var _ = Describe("Drift correction", func() {
	var name string

	setup := func(n string) {
		name = n
		create(name, 2, 0, gpuv1alpha1.PriorityMedium)
		waitRunning(name, 2)
	}

	patchDeployment := func(fn func(*appsv1.Deployment)) {
		Eventually(func() error {
			dep := &appsv1.Deployment{}
			if err := k8s.Get(ctx, key(name), dep); err != nil {
				return err
			}
			fn(dep)
			return k8s.Update(ctx, dep)
		}).Should(Succeed())
	}

	It("recreates a deleted Deployment", func() {
		setup("drift-del-deploy")
		old := deployment(name).UID
		start := time.Now()
		Expect(k8s.Delete(ctx, deployment(name), client.PropagationPolicy("Background"))).To(Succeed())
		Eventually(func() types.UID {
			dep := &appsv1.Deployment{}
			if err := k8s.Get(ctx, key(name), dep); err != nil {
				return old
			}
			return dep.UID
		}).ShouldNot(Equal(old))
		waitRunning(name, 2)
		record("deployment deleted -> Running", time.Since(start))
	})

	It("recreates a deleted Service", func() {
		setup("drift-del-svc")
		svc := &corev1.Service{}
		Expect(k8s.Get(ctx, key(name), svc)).To(Succeed())
		old := svc.UID
		start := time.Now()
		Expect(k8s.Delete(ctx, svc)).To(Succeed())
		Eventually(func() types.UID {
			s := &corev1.Service{}
			if err := k8s.Get(ctx, key(name), s); err != nil {
				return old
			}
			return s.UID
		}).ShouldNot(Equal(old))
		record("service deleted -> recreated", time.Since(start))
	})

	It("reverts a hand-edited replica count", func() {
		setup("drift-replicas")
		start := time.Now()
		patchDeployment(func(d *appsv1.Deployment) { five := int32(5); d.Spec.Replicas = &five })
		Eventually(func() int32 { return *deployment(name).Spec.Replicas }).Should(Equal(int32(2)))
		record("replicas edited -> reverted", time.Since(start))
		waitRunning(name, 2)
	})

	It("reverts a hand-edited container image", func() {
		setup("drift-image")
		start := time.Now()
		patchDeployment(func(d *appsv1.Deployment) { d.Spec.Template.Spec.Containers[0].Image = "busybox:1.36" })
		Eventually(func() string {
			return deployment(name).Spec.Template.Spec.Containers[0].Image
		}).Should(Equal(image))
		record("image edited -> reverted", time.Since(start))
		waitRunning(name, 2)
	})

	It("restores removed management labels", func() {
		setup("drift-labels")
		patchDeployment(func(d *appsv1.Deployment) { delete(d.Labels, "app.kubernetes.io/managed-by") })
		Eventually(func() map[string]string { return deployment(name).Labels }).
			Should(HaveKeyWithValue("app.kubernetes.io/managed-by", "kube-op-lite"))
	})

	It("reverts a hand-edited Service port", func() {
		setup("drift-svc-port")
		Eventually(func() error {
			s := &corev1.Service{}
			if err := k8s.Get(ctx, key(name), s); err != nil {
				return err
			}
			s.Spec.Ports[0].Port = 8080
			return k8s.Update(ctx, s)
		}).Should(Succeed())
		Eventually(func() int32 {
			s := &corev1.Service{}
			Expect(k8s.Get(ctx, key(name), s)).To(Succeed())
			return s.Spec.Ports[0].Port
		}).Should(Equal(int32(80)))
	})
})
