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
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
)

var _ = Describe("HackRFTransmitter controller", func() {
	const (
		transmitterName      = "test-hackrf-transmitter"
		transmitterNamespace = "default"
	)

	ctx := context.Background()
	transmitterKey := types.NamespacedName{Name: transmitterName, Namespace: transmitterNamespace}
	transmitter := &radiov1beta1.HackRFTransmitter{}
	reconciler := &HackRFTransmitterReconciler{}

	reconcileTransmitter := func() {
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: transmitterKey})
		Expect(err).NotTo(HaveOccurred())
	}

	BeforeEach(func() {
		frequency := resource.MustParse("100M")
		sampleRate := resource.MustParse("2M")
		txGain := resource.MustParse("14")
		transmitter = &radiov1beta1.HackRFTransmitter{
			Spec: radiov1beta1.HackRFTransmitterSpec{
				Frequency:  frequency,
				SampleRate: &sampleRate,
				TxGain:     &txGain,
				Source: radiov1beta1.HackRFTransmitterSource{
					Stream: &radiov1beta1.StreamSource{
						ContainerPort: &corev1.ContainerPort{
							ContainerPort: 1234,
							Protocol:      corev1.ProtocolTCP,
						},
					},
				},
			},
		}
		transmitter.Name = transmitterName
		transmitter.Namespace = transmitterNamespace
		reconciler = &HackRFTransmitterReconciler{
			Client:             k8sClient,
			Scheme:             k8sClient.Scheme(),
			Image:              "hackrf:test",
			SupplementalGroups: []int64{458},
		}
	})

	AfterEach(func() {
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, transmitter))).To(Succeed())
		pod := &corev1.Pod{}
		pod.Name = transmitterName
		pod.Namespace = transmitterNamespace
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, pod))).To(Succeed())
		template := &resourcev1.ResourceClaimTemplate{}
		template.Name = transmitterName
		template.Namespace = transmitterNamespace
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, template))).To(Succeed())
	})

	It("creates one owned streaming Pod wired to a HackRF DRA claim", func() {
		Expect(k8sClient.Create(ctx, transmitter)).To(Succeed())
		reconcileTransmitter()

		pod := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, transmitterKey, pod)).To(Succeed())
		Expect(pod.Spec.Containers).To(HaveLen(1))

		container := pod.Spec.Containers[0]
		Expect(container.Image).To(Equal("hackrf:test"))
		Expect(container.Command).To(Equal([]string{"/usr/local/bin/hackrf-transmitter"}))
		Expect(container.Args).To(Equal([]string{
			"--frequency", "100000000",
			"--sample-rate", "2000000",
			"--tx-gain", "14",
			"--port", "1234",
		}))
		Expect(container.Ports).To(HaveLen(1))
		Expect(container.Ports[0].ContainerPort).To(Equal(int32(1234)))
		Expect(container.VolumeMounts).To(BeEmpty())

		Expect(container.Resources.Limits).NotTo(HaveKey(HackRFResourceName))
		Expect(container.Resources.Limits).NotTo(HaveKey(RtlSdrResourceName))
		Expect(pod.Spec.ResourceClaims).To(HaveLen(1))
		Expect(pod.Spec.ResourceClaims[0].ResourceClaimTemplateName).NotTo(BeNil())
		Expect(*pod.Spec.ResourceClaims[0].ResourceClaimTemplateName).To(Equal(transmitterName))
		Expect(container.Resources.Claims).To(Equal([]corev1.ResourceClaim{{Name: "radio", Request: "radio"}}))

		template := &resourcev1.ResourceClaimTemplate{}
		Expect(k8sClient.Get(ctx, transmitterKey, template)).To(Succeed())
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

		owner := metav1.GetControllerOf(pod)
		Expect(owner).NotTo(BeNil())
		Expect(owner.Kind).To(Equal("HackRFTransmitter"))
		Expect(owner.UID).To(Equal(transmitter.UID))

		createdTransmitter := &radiov1beta1.HackRFTransmitter{}
		Expect(k8sClient.Get(ctx, transmitterKey, createdTransmitter)).To(Succeed())
		Expect(createdTransmitter.Status.State).To(Equal(radiov1beta1.HackRFTransmitterStateWaiting))
		Expect(createdTransmitter.Status.Pod).NotTo(BeNil())
		Expect(createdTransmitter.Status.Pod.Name).To(Equal(transmitterName))
		ready := meta.FindStatusCondition(createdTransmitter.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal(hackRFTransmitterPodPendingReason))

		reconcileTransmitter()
		podList := &corev1.PodList{}
		Expect(k8sClient.List(ctx, podList, client.InNamespace(transmitterNamespace))).To(Succeed())
		ownedPods := 0
		for i := range podList.Items {
			if metav1.IsControlledBy(&podList.Items[i], createdTransmitter) {
				ownedPods++
			}
		}
		Expect(ownedPods).To(Equal(1))
	})

	It("mounts the ConfigMap sample file source read-only", func() {
		transmitter.Spec.Source = radiov1beta1.HackRFTransmitterSource{
			File: &radiov1beta1.FileSource{
				ConfigMap: &corev1.ConfigMapKeySelector{
					Name: "test-samples",
					Key:  "beacon.iq",
				},
				Repeat: true,
			},
		}
		Expect(k8sClient.Create(ctx, transmitter)).To(Succeed())
		reconcileTransmitter()

		pod := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, transmitterKey, pod)).To(Succeed())
		container := pod.Spec.Containers[0]

		Expect(container.Args).To(Equal([]string{
			"--frequency", "100000000",
			"--sample-rate", "2000000",
			"--tx-gain", "14",
			"--file", "/samples/beacon.iq",
			"--repeat",
		}))
		Expect(container.Ports).To(BeEmpty())
		Expect(container.VolumeMounts).To(HaveLen(1))
		Expect(container.VolumeMounts[0].Name).To(Equal("samples"))
		Expect(container.VolumeMounts[0].MountPath).To(Equal(hackRFTransmitterSampleMountDir))
		Expect(container.VolumeMounts[0].ReadOnly).To(BeTrue())

		Expect(pod.Spec.Volumes).To(HaveLen(1))
		Expect(pod.Spec.Volumes[0].Name).To(Equal("samples"))
		Expect(pod.Spec.Volumes[0].VolumeSource.ConfigMap).NotTo(BeNil())
		Expect(pod.Spec.Volumes[0].VolumeSource.ConfigMap.Name).To(Equal("test-samples"))
	})

	It("mounts the PersistentVolumeClaim sample file source read-only", func() {
		transmitter.Spec.Source = radiov1beta1.HackRFTransmitterSource{
			File: &radiov1beta1.FileSource{
				PersistentVolumeClaim: &radiov1beta1.PersistentVolumeClaimFileSource{
					ClaimName: "test-recordings",
					Path:      "recordings/cw.iq",
				},
			},
		}
		Expect(k8sClient.Create(ctx, transmitter)).To(Succeed())
		reconcileTransmitter()

		pod := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, transmitterKey, pod)).To(Succeed())
		container := pod.Spec.Containers[0]

		Expect(container.Args).To(Equal([]string{
			"--frequency", "100000000",
			"--sample-rate", "2000000",
			"--tx-gain", "14",
			"--file", "/samples/recordings/cw.iq",
		}))

		Expect(pod.Spec.Volumes).To(HaveLen(1))
		Expect(pod.Spec.Volumes[0].VolumeSource.PersistentVolumeClaim).NotTo(BeNil())
		Expect(pod.Spec.Volumes[0].VolumeSource.PersistentVolumeClaim.ClaimName).To(Equal("test-recordings"))
		Expect(pod.Spec.Volumes[0].VolumeSource.PersistentVolumeClaim.ReadOnly).To(BeTrue())
	})

	It("uses the API and controller defaults", func() {
		transmitter.Spec.SampleRate = nil
		transmitter.Spec.TxGain = nil
		transmitter.Spec.Source = radiov1beta1.HackRFTransmitterSource{
			Stream: &radiov1beta1.StreamSource{},
		}
		reconciler.Image = ""
		Expect(k8sClient.Create(ctx, transmitter)).To(Succeed())
		Expect(transmitter.Spec.SampleRate).NotTo(BeNil())
		Expect(transmitter.Spec.SampleRate.Value()).To(Equal(hackRFTransmitterDefaultSampleRate))
		Expect(transmitter.Spec.TxGain).NotTo(BeNil())
		Expect(transmitter.Spec.TxGain.Value()).To(Equal(hackRFTransmitterDefaultTxGain))

		reconcileTransmitter()

		pod := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, transmitterKey, pod)).To(Succeed())
		container := pod.Spec.Containers[0]
		Expect(container.Image).To(Equal(HackRFDefaultImage))
		Expect(container.Args).To(Equal([]string{
			"--frequency", "100000000",
			"--sample-rate", "10000000",
			"--tx-gain", "0",
			"--port", "1234",
		}))
	})

	It("updates status from the transmitter Pod phase", func() {
		Expect(k8sClient.Create(ctx, transmitter)).To(Succeed())
		reconcileTransmitter()

		pod := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, transmitterKey, pod)).To(Succeed())
		pod.Status.Phase = corev1.PodRunning
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		reconcileTransmitter()

		createdTransmitter := &radiov1beta1.HackRFTransmitter{}
		Expect(k8sClient.Get(ctx, transmitterKey, createdTransmitter)).To(Succeed())
		Expect(createdTransmitter.Status.State).To(Equal(radiov1beta1.HackRFTransmitterStateRunning))
		ready := meta.FindStatusCondition(createdTransmitter.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionTrue))
		Expect(ready.Reason).To(Equal(hackRFTransmitterPodRunningReason))

		pod.Status.Phase = corev1.PodFailed
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		reconcileTransmitter()

		Expect(k8sClient.Get(ctx, transmitterKey, createdTransmitter)).To(Succeed())
		Expect(createdTransmitter.Status.State).To(Equal(radiov1beta1.HackRFTransmitterStateFailed))
		ready = meta.FindStatusCondition(createdTransmitter.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal(radiov1beta1.PodFailedReason))
	})

	It("does nothing when the transmitter no longer exists", func() {
		reconcileTransmitter()
	})
})
