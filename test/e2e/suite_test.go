//go:build e2e

// Package e2e runs the operator end to end against a real Kind cluster with the
// Helm chart installed (see `make test-e2e`). It talks to whatever cluster the
// current kubeconfig points at.
package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/config"

	gpuv1alpha1 "github.com/Arsh624/kube-op-lite/api/v1alpha1"
)

const (
	ns          = "default"
	image       = "nginx:1.27"
	waitTimeout = 3 * time.Minute
	poll        = 250 * time.Millisecond

	operatorNS     = "kube-op-lite-system"
	operatorDeploy = "deploy/kube-op-lite-kube-op-lite-controller-manager"
)

var (
	ctx = context.Background()
	k8s client.Client

	timingsMu sync.Mutex
	timings   = map[string][]time.Duration{}
)

func TestE2E(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "kube-op-lite e2e")
}

var _ = BeforeSuite(func() {
	scheme := runtime.NewScheme()
	Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
	Expect(gpuv1alpha1.AddToScheme(scheme)).To(Succeed())
	var err error
	k8s, err = client.New(config.GetConfigOrDie(), client.Options{Scheme: scheme})
	Expect(err).NotTo(HaveOccurred())
	SetDefaultEventuallyTimeout(waitTimeout)
	SetDefaultEventuallyPollingInterval(poll)
})

// AfterSuite prints recovery timings and fails the run if the race-enabled
// operator binary reported any data race during the suite.
var _ = AfterSuite(func() {
	report := timingReport()
	fmt.Fprint(GinkgoWriter, report)
	if f := os.Getenv("GITHUB_STEP_SUMMARY"); f != "" {
		_ = os.WriteFile(f, []byte(report), 0o644)
	}
	logs, err := exec.Command("kubectl", "logs", "-n", operatorNS, operatorDeploy, "--tail=-1").CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), string(logs))
	// Optimistic-concurrency conflicts are reconcile races that lost a write;
	// they are retried, but each one is a code path worth knowing about.
	out := fmt.Sprintf("\n| operator log | count |\n|---|---|\n| reconciler errors | %d |\n| update conflicts | %d |\n| data races | %d |\n",
		strings.Count(string(logs), "Reconciler error"),
		strings.Count(string(logs), "the object has been modified"),
		strings.Count(string(logs), "WARNING: DATA RACE"))
	fmt.Fprint(GinkgoWriter, out)
	if f := os.Getenv("GITHUB_STEP_SUMMARY"); f != "" {
		_ = os.WriteFile(f, []byte(report+out), 0o644)
	}
	Expect(strings.Count(string(logs), "WARNING: DATA RACE")).To(BeZero(), "operator reported data races")
})

func record(name string, d time.Duration) {
	timingsMu.Lock()
	defer timingsMu.Unlock()
	timings[name] = append(timings[name], d)
	GinkgoWriter.Printf("TIMING %s %.2fs\n", name, d.Seconds())
}

func timingReport() string {
	timingsMu.Lock()
	defer timingsMu.Unlock()
	names := make([]string, 0, len(timings))
	for n := range timings {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("## e2e recovery timings\n\n| scenario | runs | max (s) |\n|---|---|---|\n")
	for _, n := range names {
		var max time.Duration
		for _, d := range timings[n] {
			if d > max {
				max = d
			}
		}
		fmt.Fprintf(&b, "| %s | %d | %.2f |\n", n, len(timings[n]), max.Seconds())
	}
	return b.String()
}

func key(name string) types.NamespacedName { return types.NamespacedName{Name: name, Namespace: ns} }

func newWorkload(name string, replicas, gpus int32, prio gpuv1alpha1.Priority) *gpuv1alpha1.GpuWorkload {
	return &gpuv1alpha1.GpuWorkload{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       gpuv1alpha1.GpuWorkloadSpec{Replicas: replicas, Image: image, GpuCount: gpus, Priority: prio},
	}
}

// create applies a workload and registers its cleanup.
func create(name string, replicas, gpus int32, prio gpuv1alpha1.Priority) *gpuv1alpha1.GpuWorkload {
	wl := newWorkload(name, replicas, gpus, prio)
	Expect(k8s.Create(ctx, wl)).To(Succeed())
	DeferCleanup(func() { deleteAndWait(name) })
	return wl
}

func get(name string) *gpuv1alpha1.GpuWorkload {
	wl := &gpuv1alpha1.GpuWorkload{}
	Expect(k8s.Get(ctx, key(name), wl)).To(Succeed())
	return wl
}

// update re-reads the workload and applies fn, retrying on conflicts.
func update(name string, fn func(*gpuv1alpha1.GpuWorkload)) {
	Eventually(func() error {
		wl := &gpuv1alpha1.GpuWorkload{}
		if err := k8s.Get(ctx, key(name), wl); err != nil {
			return err
		}
		fn(wl)
		return k8s.Update(ctx, wl)
	}).Should(Succeed())
}

func deployment(name string) *appsv1.Deployment {
	dep := &appsv1.Deployment{}
	Expect(k8s.Get(ctx, key(name), dep)).To(Succeed())
	return dep
}

// waitRunning waits until status reports Running with every replica available.
func waitRunning(name string, replicas int32) {
	Eventually(func(g Gomega) {
		wl := &gpuv1alpha1.GpuWorkload{}
		g.Expect(k8s.Get(ctx, key(name), wl)).To(Succeed())
		g.Expect(wl.Status.Phase).To(Equal(gpuv1alpha1.PhaseRunning))
		g.Expect(wl.Status.AvailableReplicas).To(Equal(replicas))
	}).Should(Succeed())
}

func waitPhase(name string, phase gpuv1alpha1.GpuWorkloadPhase) {
	Eventually(func() gpuv1alpha1.GpuWorkloadPhase {
		wl := &gpuv1alpha1.GpuWorkload{}
		if err := k8s.Get(ctx, key(name), wl); err != nil {
			return ""
		}
		return wl.Status.Phase
	}).Should(Equal(phase))
}

func pods(name string) []corev1.Pod {
	var list corev1.PodList
	Expect(k8s.List(ctx, &list, client.InNamespace(ns), client.MatchingLabels{"gpu.kube-op-lite.io/workload": name})).To(Succeed())
	return list.Items
}

func deleteAndWait(name string) {
	err := k8s.Delete(ctx, newWorkload(name, 1, 0, ""))
	if apierrors.IsNotFound(err) {
		return
	}
	Expect(err).NotTo(HaveOccurred())
	Eventually(func() bool {
		return apierrors.IsNotFound(k8s.Get(ctx, key(name), &gpuv1alpha1.GpuWorkload{}))
	}).Should(BeTrue())
	// Wait for garbage collection too, so the next spec sees free GPUs.
	Eventually(func() int { return len(pods(name)) }).Should(BeZero())
}
