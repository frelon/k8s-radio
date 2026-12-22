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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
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
			Client:      k8sClient,
			Scheme:      k8sClient.Scheme(),
			HackRFImage: "hackrf:test",
			RtlSdrImage: "rtl-sdr:test",
		}
	})

	AfterEach(func() {
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, sweep))).To(Succeed())
		pod := &corev1.Pod{}
		pod.Name = sweepName
		pod.Namespace = sweepNamespace
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, pod))).To(Succeed())
	})

	It("creates one owned Pod wired to the HackRF device-plugin", func() {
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

		device, ok := container.Resources.Limits[HackRFResourceName]
		Expect(ok).To(BeTrue())
		Expect(device.Value()).To(Equal(int64(1)))
		_, ok = container.Resources.Limits[RtlSdrResourceName]
		Expect(ok).To(BeFalse())

		Expect(container.SecurityContext).NotTo(BeNil())
		Expect(container.SecurityContext.RunAsUser).NotTo(BeNil())
		Expect(*container.SecurityContext.RunAsUser).To(Equal(int64(0)))
		Expect(container.SecurityContext.ReadOnlyRootFilesystem).NotTo(BeNil())
		Expect(*container.SecurityContext.ReadOnlyRootFilesystem).To(BeTrue())
		Expect(container.SecurityContext.AllowPrivilegeEscalation).NotTo(BeNil())
		Expect(*container.SecurityContext.AllowPrivilegeEscalation).To(BeFalse())
		Expect(container.SecurityContext.Capabilities).NotTo(BeNil())
		Expect(container.SecurityContext.Capabilities.Drop).To(Equal([]corev1.Capability{"ALL"}))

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

	It("creates one owned Pod wired to the RTL-SDR device-plugin", func() {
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

		device, ok := container.Resources.Limits[RtlSdrResourceName]
		Expect(ok).To(BeTrue())
		Expect(device.Value()).To(Equal(int64(1)))
		_, ok = container.Resources.Limits[HackRFResourceName]
		Expect(ok).To(BeFalse())

		Expect(container.SecurityContext).NotTo(BeNil())
		Expect(container.SecurityContext.RunAsUser).NotTo(BeNil())
		Expect(*container.SecurityContext.RunAsUser).To(Equal(int64(65532)))
		Expect(container.SecurityContext.RunAsNonRoot).NotTo(BeNil())
		Expect(*container.SecurityContext.RunAsNonRoot).To(BeTrue())
		Expect(*container.SecurityContext.ReadOnlyRootFilesystem).To(BeTrue())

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
