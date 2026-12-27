/*
Copyright 2024.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
)

var _ = Describe("Sweep controller", func() {
	const (
		sweepName      = "test-sweep"
		sweepNamespace = "default"
	)

	ctx := context.Background()
	sweepKey := types.NamespacedName{Name: sweepName, Namespace: sweepNamespace}
	sweep := &radiov1beta1.Sweep{}
	reconciler := &SweepReconciler{}

	reconcileSweep := func() {
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: sweepKey})
		Expect(err).NotTo(HaveOccurred())
	}

	sweepPod := func() *corev1.Pod {
		pod := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, sweepKey, pod)).To(Succeed())
		Expect(pod.Spec.Containers).To(HaveLen(1))
		return pod
	}

	BeforeEach(func() {
		sweep = &radiov1beta1.Sweep{
			Spec: radiov1beta1.SweepSpec{
				Device: radiov1beta1.SweepDevice{
					HackRF: &radiov1beta1.HackRFSweepDevice{},
				},
				Range: radiov1beta1.FrequencyRange{
					Start: resource.MustParse("88M"),
					Stop:  resource.MustParse("108M"),
				},
				BinWidth: resource.NewQuantity(100_000, resource.DecimalSI),
				Duration: &metav1.Duration{Duration: 300_000_000_000},
			},
		}
		sweep.Name = sweepName
		sweep.Namespace = sweepNamespace
		reconciler = &SweepReconciler{
			Client:                   k8sClient,
			Scheme:                   k8sClient.Scheme(),
			HackRFImage:              "hackrf:test",
			RtlSdrImage:              "rtl-sdr:test",
			HackRFSupplementalGroups: []int64{458},
			RtlSdrSupplementalGroups: []int64{462},
		}
	})

	AfterEach(func() {
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, sweep))).To(Succeed())
		pod := &corev1.Pod{}
		pod.Name = sweepName
		pod.Namespace = sweepNamespace
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, pod))).To(Succeed())
		template := &resourcev1.ResourceClaimTemplate{}
		template.Name = sweepName
		template.Namespace = sweepNamespace
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, template))).To(Succeed())
	})

	It("creates one owned Pod wired to a HackRF DRA claim", func() {
		Expect(k8sClient.Create(ctx, sweep)).To(Succeed())
		reconcileSweep()

		pod := sweepPod()
		Expect(pod.Spec.Containers).To(HaveLen(1))

		container := pod.Spec.Containers[0]
		Expect(container.Image).To(Equal("hackrf:test"))
		Expect(container.Command).To(Equal([]string{"/usr/bin/timeout", "--preserve-status", "300s", "hackrf_sweep"}))
		Expect(container.Args).To(Equal([]string{
			"-f", "88:108",
			"-l", "32",
			"-g", "20",
			"-w", "100000",
		}))

		Expect(container.Resources.Limits).NotTo(HaveKey(HackRFResourceName))
		Expect(container.Resources.Limits).NotTo(HaveKey(RtlSdrResourceName))
		Expect(pod.Spec.ResourceClaims).To(HaveLen(1))
		Expect(container.Resources.Claims).To(Equal([]corev1.ResourceClaim{{Name: "radio", Request: "radio"}}))

		template := &resourcev1.ResourceClaimTemplate{}
		Expect(k8sClient.Get(ctx, sweepKey, template)).To(Succeed())
		request := template.Spec.Spec.Devices.Requests[0]
		Expect(request.Exactly).NotTo(BeNil())
		Expect(request.Exactly.DeviceClassName).To(Equal("k8s-radio-hackrf.frelon.se"))
		Expect(request.Exactly.Selectors).NotTo(BeEmpty())

		Expect(container.SecurityContext).NotTo(BeNil())
		Expect(container.SecurityContext.RunAsUser).NotTo(BeNil())
		Expect(*container.SecurityContext.RunAsUser).To(Equal(int64(65532)))
		Expect(container.SecurityContext.RunAsNonRoot).NotTo(BeNil())
		Expect(*container.SecurityContext.RunAsNonRoot).To(BeTrue())
		Expect(container.SecurityContext.ReadOnlyRootFilesystem).NotTo(BeNil())
		Expect(*container.SecurityContext.ReadOnlyRootFilesystem).To(BeTrue())
		Expect(container.SecurityContext.AllowPrivilegeEscalation).NotTo(BeNil())
		Expect(*container.SecurityContext.AllowPrivilegeEscalation).To(BeFalse())
		Expect(container.SecurityContext.Capabilities).NotTo(BeNil())
		Expect(container.SecurityContext.Capabilities.Drop).To(Equal([]corev1.Capability{"ALL"}))
		Expect(pod.Spec.SecurityContext).NotTo(BeNil())
		Expect(pod.Spec.SecurityContext.SupplementalGroups).To(Equal([]int64{458}))

		Expect(pod.Spec.RestartPolicy).To(Equal(corev1.RestartPolicyOnFailure))

		owner := metav1.GetControllerOf(pod)
		Expect(owner).NotTo(BeNil())
		Expect(owner.Kind).To(Equal("Sweep"))
		Expect(owner.UID).To(Equal(sweep.UID))

		createdSweep := &radiov1beta1.Sweep{}
		Expect(k8sClient.Get(ctx, sweepKey, createdSweep)).To(Succeed())
		Expect(createdSweep.Status.State).To(Equal(radiov1beta1.SweepStateWaiting))
		Expect(createdSweep.Status.Pod).NotTo(BeNil())
		Expect(createdSweep.Status.Pod.Name).To(Equal(sweepName))
		ready := meta.FindStatusCondition(createdSweep.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal(hackRFPodPendingReason))
	})

	It("snaps the HackRF range to whole MHz", func() {
		sweep.Spec.Range = radiov1beta1.FrequencyRange{
			Start: resource.MustParse("88.2M"),
			Stop:  resource.MustParse("108.6M"),
		}
		sweep.Spec.Device.HackRF.LnaGain = resource.NewQuantity(16, resource.DecimalSI)
		Expect(k8sClient.Create(ctx, sweep)).To(Succeed())
		reconcileSweep()

		container := sweepPod().Spec.Containers[0]
		Expect(container.Args).To(ContainElements("-f", "88:109", "-l", "16"))
	})

	It("creates one owned Pod wired to an RTL-SDR DRA claim", func() {
		sweep.Spec = radiov1beta1.SweepSpec{
			Device: radiov1beta1.SweepDevice{
				RtlSdr: &radiov1beta1.RtlSdrSweepDevice{
					Version: radiov1beta1.V4,
					Gain:    resource.NewQuantity(20, resource.DecimalSI),
				},
			},
			Range: radiov1beta1.FrequencyRange{
				Start: resource.MustParse("88M"),
				Stop:  resource.MustParse("108M"),
			},
			BinWidth: resource.NewQuantity(125_000, resource.DecimalSI),
		}
		Expect(k8sClient.Create(ctx, sweep)).To(Succeed())
		reconcileSweep()

		pod := sweepPod()

		container := pod.Spec.Containers[0]
		Expect(container.Image).To(Equal("rtl-sdr:test"))
		Expect(container.Command).To(Equal([]string{"/bin/rtl_power"}))
		Expect(container.Args).To(Equal([]string{
			"-f", "88000000:108000000:125000",
			"-g", "20",
			"-",
		}))

		Expect(container.Resources.Limits).NotTo(HaveKey(HackRFResourceName))
		Expect(container.Resources.Limits).NotTo(HaveKey(RtlSdrResourceName))
		Expect(pod.Spec.ResourceClaims).To(HaveLen(1))
		Expect(container.Resources.Claims).To(Equal([]corev1.ResourceClaim{{Name: "radio", Request: "radio"}}))

		template := &resourcev1.ResourceClaimTemplate{}
		Expect(k8sClient.Get(ctx, sweepKey, template)).To(Succeed())
		request := template.Spec.Spec.Devices.Requests[0]
		Expect(request.Exactly).NotTo(BeNil())
		Expect(request.Exactly.DeviceClassName).To(Equal("k8s-radio-rtl-sdr.frelon.se"))
		Expect(request.Exactly.Selectors).NotTo(BeEmpty())

		Expect(container.SecurityContext).NotTo(BeNil())
		Expect(container.SecurityContext.RunAsUser).NotTo(BeNil())
		Expect(*container.SecurityContext.RunAsUser).To(Equal(int64(65532)))
		Expect(container.SecurityContext.RunAsNonRoot).NotTo(BeNil())
		Expect(*container.SecurityContext.RunAsNonRoot).To(BeTrue())
		Expect(*container.SecurityContext.ReadOnlyRootFilesystem).To(BeTrue())
		Expect(pod.Spec.SecurityContext).NotTo(BeNil())
		Expect(pod.Spec.SecurityContext.SupplementalGroups).To(Equal([]int64{462}))

		owner := metav1.GetControllerOf(pod)
		Expect(owner).NotTo(BeNil())
		Expect(owner.Kind).To(Equal("Sweep"))
	})

	It("runs a run-forever RTL-SDR sweep with default bin width when omitted", func() {
		sweep.Spec = radiov1beta1.SweepSpec{
			Device: radiov1beta1.SweepDevice{
				RtlSdr: &radiov1beta1.RtlSdrSweepDevice{
					Version: radiov1beta1.V4,
				},
			},
			Range: radiov1beta1.FrequencyRange{
				Start: resource.MustParse("100M"),
				Stop:  resource.MustParse("1G"),
			},
		}
		reconciler.RtlSdrImage = ""
		Expect(k8sClient.Create(ctx, sweep)).To(Succeed())
		Expect(sweep.Spec.BinWidth).NotTo(BeNil())
		Expect(sweep.Spec.BinWidth.Value()).To(Equal(int64(100_000)))

		reconcileSweep()

		container := sweepPod().Spec.Containers[0]
		Expect(container.Image).To(Equal(RtlSdrDefaultImage))
		Expect(container.Args).To(Equal([]string{
			"-f", "100000000:1000000000:100000",
			"-",
		}))
	})

	It("updates status from the sweep Pod phase", func() {
		Expect(k8sClient.Create(ctx, sweep)).To(Succeed())
		reconcileSweep()

		pod := sweepPod()
		pod.Status.Phase = corev1.PodRunning
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		reconcileSweep()

		createdSweep := &radiov1beta1.Sweep{}
		Expect(k8sClient.Get(ctx, sweepKey, createdSweep)).To(Succeed())
		Expect(createdSweep.Status.State).To(Equal(radiov1beta1.SweepStateRunning))
		ready := meta.FindStatusCondition(createdSweep.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionTrue))
		Expect(ready.Reason).To(Equal(hackRFPodRunningReason))

		pod.Status.Phase = corev1.PodSucceeded
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		reconcileSweep()

		Expect(k8sClient.Get(ctx, sweepKey, createdSweep)).To(Succeed())
		Expect(createdSweep.Status.State).To(Equal(radiov1beta1.SweepStateCompleted))
		ready = meta.FindStatusCondition(createdSweep.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal("SweepComplete"))
	})

	It("reports a failed status when the sweep Pod fails", func() {
		Expect(k8sClient.Create(ctx, sweep)).To(Succeed())
		reconcileSweep()

		pod := sweepPod()
		pod.Status.Phase = corev1.PodFailed
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		reconcileSweep()

		createdSweep := &radiov1beta1.Sweep{}
		Expect(k8sClient.Get(ctx, sweepKey, createdSweep)).To(Succeed())
		Expect(createdSweep.Status.State).To(Equal(radiov1beta1.SweepStateFailed))
		ready := meta.FindStatusCondition(createdSweep.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Reason).To(Equal(radiov1beta1.PodFailedReason))
	})

	It("reports a failure when a run-forever sweep Pod exits on its own", func() {
		sweep.Spec.Duration = nil
		Expect(k8sClient.Create(ctx, sweep)).To(Succeed())
		reconcileSweep()

		pod := sweepPod()
		pod.Status.Phase = corev1.PodSucceeded
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		reconcileSweep()

		createdSweep := &radiov1beta1.Sweep{}
		Expect(k8sClient.Get(ctx, sweepKey, createdSweep)).To(Succeed())
		Expect(createdSweep.Status.State).To(Equal(radiov1beta1.SweepStateFailed))
		ready := meta.FindStatusCondition(createdSweep.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Reason).To(Equal(radiov1beta1.PodFailedReason))
	})

	It("rejects ambiguous devices", func() {
		sweep.Spec.Device = radiov1beta1.SweepDevice{
			HackRF: &radiov1beta1.HackRFSweepDevice{},
			RtlSdr: &radiov1beta1.RtlSdrSweepDevice{Version: radiov1beta1.V4},
		}
		Expect(k8sClient.Create(ctx, sweep)).To(Succeed())

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: sweepKey})
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("exactly one of hackrf or rtlSdr"))
	})

	It("does nothing when the sweep no longer exists", func() {
		reconcileSweep()
	})
})

// fakeSweepLog streams generated sweep rows as the stdout of every Sweep
// Pod. set() switches the row content to simulate a new Pod incarnation
// producing a different spectrum.
type fakeSweepLog struct {
	mu    sync.Mutex
	hzLow int64
	power string
}

func (f *fakeSweepLog) set(hzLow int64, power string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hzLow, f.power = hzLow, power
}

func (f *fakeSweepLog) rows() (int64, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hzLow, f.power
}

func (f *fakeSweepLog) Stream(ctx context.Context, _ types.NamespacedName) (io.ReadCloser, error) {
	reader, writer := io.Pipe()

	go func() {
		defer func() {
			_ = writer.Close()
		}()

		base := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
		for i := 0; ; i++ {
			select {
			case <-ctx.Done():
				return
			default:
			}

			hzLow, power := f.rows()
			clock := base.Add(time.Duration(i) * 100 * time.Millisecond).Format("2006-01-02, 15:04:05.000000")
			if _, err := fmt.Fprintf(writer, "%s, %d, %d, 1000, 4, %s\n", clock, hzLow, hzLow+5_000_000, power); err != nil {
				return
			}

			time.Sleep(10 * time.Millisecond)
		}
	}()

	return reader, nil
}

var _ = Describe("Sweep signal detection", func() {
	const detectSweepName = "test-sweep-signals"

	var (
		ctx        = context.Background()
		sweep      *radiov1beta1.Sweep
		reconciler *SweepReconciler
		detLogs    *fakeSweepLog
	)

	reconcileDetect := func() {
		key := types.NamespacedName{Name: detectSweepName, Namespace: "default"}
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
	}

	BeforeEach(func() {
		sweep = &radiov1beta1.Sweep{
			Spec: radiov1beta1.SweepSpec{
				Device: radiov1beta1.SweepDevice{
					HackRF: &radiov1beta1.HackRFSweepDevice{},
				},
				Range: radiov1beta1.FrequencyRange{
					Start: resource.MustParse("88M"),
					Stop:  resource.MustParse("108M"),
				},
				BinWidth: resource.NewQuantity(100_000, resource.DecimalSI),
				Detection: &radiov1beta1.Detection{
					Threshold:  new(-40.0),
					MaxSignals: new(int32(8)),
				},
			},
		}
		sweep.Name = detectSweepName
		sweep.Namespace = "default"

		// A lone strong bin (-19 dB) among weak neighbours at
		// 100.000–100.003 MHz.
		detLogs = &fakeSweepLog{hzLow: 100_000_000, power: "-50, -20, -19, -55"}

		reconciler = &SweepReconciler{
			Client:      k8sClient,
			Scheme:      k8sClient.Scheme(),
			HackRFImage: "hackrf:test",
			// Flushing every 50 ms keeps the test fast.
			SignalFlushInterval: 50 * time.Millisecond,
			LogStreamer:         detLogs,
		}
	})

	AfterEach(func() {
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, sweep))).To(Succeed())
		pod := &corev1.Pod{}
		pod.Name, pod.Namespace = detectSweepName, "default"
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, pod))).To(Succeed())
		template := &resourcev1.ResourceClaimTemplate{}
		template.Name, template.Namespace = detectSweepName, "default"
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, template))).To(Succeed())
	})

	// setRunning marks the sweep Pod as running and reconciles, which
	// starts the signal detection stream.
	setRunning := func() {
		pod := &corev1.Pod{}
		podKey := types.NamespacedName{Name: detectSweepName, Namespace: "default"}
		Expect(k8sClient.Get(ctx, podKey, pod)).To(Succeed())
		pod.Status.Phase = corev1.PodRunning
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: podKey})
		Expect(err).NotTo(HaveOccurred())
	}

	It("publishes found signals to the Sweep status", func() {
		Expect(k8sClient.Create(ctx, sweep)).To(Succeed())
		reconcileDetect()
		setRunning()

		detectKey := types.NamespacedName{Name: detectSweepName, Namespace: "default"}
		created := &radiov1beta1.Sweep{}

		Eventually(func(g Gomega) {
			g.Expect(k8sClient.Get(ctx, detectKey, created)).To(Succeed())
			g.Expect(created.Status.SignalCount).To(Equal(int32(1)))
			g.Expect(created.Status.Signals).To(HaveLen(1))
		}, 10*time.Second, 100*time.Millisecond).Should(Succeed())

		signal := created.Status.Signals[0]
		// The above-threshold bins are 100.001–100.002 MHz.
		Expect(signal.Center.Value()).To(Equal(int64(100_001_500)))
		Expect(signal.Bandwidth.Value()).To(Equal(int64(2000)))
		Expect(signal.Peak).To(Equal(float64(-19)))
		Expect(signal.PeakFrequency.Value()).To(Equal(int64(100_002_000)))
		Expect(signal.FirstSeenAt.Time).NotTo(BeZero())
		Expect(signal.LastSeenAt.Time).NotTo(BeZero())
		Expect(created.Status.LastSweepTime).NotTo(BeNil())
	})

	It("resets the signal list when the sweep Pod is recreated", func() {
		Expect(k8sClient.Create(ctx, sweep)).To(Succeed())
		reconcileDetect()
		setRunning()

		detectKey := types.NamespacedName{Name: detectSweepName, Namespace: "default"}
		created := &radiov1beta1.Sweep{}
		Eventually(func(g Gomega) {
			g.Expect(k8sClient.Get(ctx, detectKey, created)).To(Succeed())
			g.Expect(created.Status.SignalCount).To(Equal(int32(1)))
			g.Expect(created.Status.Signals[0].Center.Value()).To(Equal(int64(100_001_500)))
		}, 10*time.Second, 100*time.Millisecond).Should(Succeed())

		// Delete the Pod; the replacement Pod reports a different spectrum.
		pod := &corev1.Pod{}
		pod.Name, pod.Namespace = detectSweepName, "default"
		Expect(k8sClient.Delete(ctx, pod)).To(Succeed())
		reconcileDetect()
		detLogs.set(200_000_000, "-50, -10, -55")
		setRunning()

		Eventually(func(g Gomega) {
			g.Expect(k8sClient.Get(ctx, detectKey, created)).To(Succeed())
			g.Expect(created.Status.SignalCount).To(Equal(int32(1)))
			g.Expect(created.Status.Signals[0].Center.Value()).To(Equal(int64(200_001_000)))
			g.Expect(created.Status.Signals[0].Peak).To(Equal(float64(-10)))
		}, 10*time.Second, 100*time.Millisecond).Should(Succeed())
	})
})
