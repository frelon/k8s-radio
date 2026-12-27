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

var _ = Describe("HackRFReceiver controller", func() {
	const (
		receiverName      = "test-hackrf-receiver"
		receiverNamespace = "default"
	)

	ctx := context.Background()
	receiverKey := types.NamespacedName{Name: receiverName, Namespace: receiverNamespace}
	receiver := &radiov1beta1.HackRFReceiver{}
	reconciler := &HackRFReceiverReconciler{}

	reconcileReceiver := func() {
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: receiverKey})
		Expect(err).NotTo(HaveOccurred())
	}

	BeforeEach(func() {
		frequency := resource.MustParse("100M")
		sampleRate := resource.MustParse("2M")
		receiver = &radiov1beta1.HackRFReceiver{
			Spec: radiov1beta1.HackRFReceiverSpec{
				Frequency:  frequency,
				SampleRate: &sampleRate,
				ContainerPort: &corev1.ContainerPort{
					ContainerPort: 1235,
					Protocol:      corev1.ProtocolTCP,
				},
			},
		}
		receiver.Name = receiverName
		receiver.Namespace = receiverNamespace
		reconciler = &HackRFReceiverReconciler{
			Client:             k8sClient,
			Scheme:             k8sClient.Scheme(),
			Image:              "hackrf:test",
			SupplementalGroups: []int64{458},
		}
	})

	AfterEach(func() {
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, receiver))).To(Succeed())
		pod := &corev1.Pod{}
		pod.Name = receiverName
		pod.Namespace = receiverNamespace
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, pod))).To(Succeed())
		template := &resourcev1.ResourceClaimTemplate{}
		template.Name = receiverName
		template.Namespace = receiverNamespace
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, template))).To(Succeed())
	})

	It("creates one owned Pod wired to a HackRF DRA claim", func() {
		Expect(k8sClient.Create(ctx, receiver)).To(Succeed())
		reconcileReceiver()

		pod := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, receiverKey, pod)).To(Succeed())
		Expect(pod.Spec.Containers).To(HaveLen(1))

		container := pod.Spec.Containers[0]
		Expect(container.Image).To(Equal("hackrf:test"))
		Expect(container.Command).To(Equal([]string{"/usr/local/bin/hackrf-receiver"}))
		Expect(container.Args).To(Equal([]string{
			"--frequency", "100000000",
			"--sample-rate", "2000000",
			"--port", "1235",
		}))
		Expect(container.Ports).To(HaveLen(1))
		Expect(container.Ports[0].ContainerPort).To(Equal(int32(1235)))

		Expect(container.Resources.Limits).NotTo(HaveKey(HackRFResourceName))
		Expect(container.Resources.Limits).NotTo(HaveKey(RtlSdrResourceName))
		Expect(pod.Spec.ResourceClaims).To(HaveLen(1))
		Expect(pod.Spec.ResourceClaims[0].ResourceClaimTemplateName).NotTo(BeNil())
		Expect(*pod.Spec.ResourceClaims[0].ResourceClaimTemplateName).To(Equal(receiverName))
		Expect(container.Resources.Claims).To(Equal([]corev1.ResourceClaim{{Name: "radio", Request: "radio"}}))

		template := &resourcev1.ResourceClaimTemplate{}
		Expect(k8sClient.Get(ctx, receiverKey, template)).To(Succeed())
		Expect(template.Spec.Spec.Devices.Requests).To(HaveLen(1))
		request := template.Spec.Spec.Devices.Requests[0]
		Expect(request.Exactly).NotTo(BeNil())
		Expect(request.Exactly.DeviceClassName).To(Equal("k8s-radio-hackrf.frelon.se"))
		Expect(request.Exactly.Selectors).NotTo(BeEmpty())
		Expect(metav1.GetControllerOf(template)).NotTo(BeNil())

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
		Expect(owner.Kind).To(Equal("HackRFReceiver"))
		Expect(owner.UID).To(Equal(receiver.UID))

		createdReceiver := &radiov1beta1.HackRFReceiver{}
		Expect(k8sClient.Get(ctx, receiverKey, createdReceiver)).To(Succeed())
		Expect(createdReceiver.Status.State).To(Equal(radiov1beta1.HackRFStateWaiting))
		Expect(createdReceiver.Status.Pod).NotTo(BeNil())
		Expect(createdReceiver.Status.Pod.Name).To(Equal(receiverName))
		ready := meta.FindStatusCondition(createdReceiver.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal(hackRFPodPendingReason))

		reconcileReceiver()
		podList := &corev1.PodList{}
		Expect(k8sClient.List(ctx, podList, client.InNamespace(receiverNamespace))).To(Succeed())
		ownedPods := 0
		for i := range podList.Items {
			if metav1.IsControlledBy(&podList.Items[i], createdReceiver) {
				ownedPods++
			}
		}
		Expect(ownedPods).To(Equal(1))
	})

	It("uses the API and controller defaults", func() {
		receiver.Spec.SampleRate = nil
		receiver.Spec.ContainerPort = nil
		reconciler.Image = ""
		Expect(k8sClient.Create(ctx, receiver)).To(Succeed())
		Expect(receiver.Spec.SampleRate).NotTo(BeNil())
		Expect(receiver.Spec.SampleRate.Value()).To(Equal(hackRFDefaultSampleRate))

		reconcileReceiver()

		pod := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, receiverKey, pod)).To(Succeed())
		container := pod.Spec.Containers[0]
		Expect(container.Image).To(Equal(HackRFDefaultImage))
		Expect(container.Args).To(Equal([]string{
			"--frequency", "100000000",
			"--sample-rate", "10000000",
			"--port", "1234",
		}))
	})

	It("updates status from the receiver Pod phase", func() {
		Expect(k8sClient.Create(ctx, receiver)).To(Succeed())
		reconcileReceiver()

		pod := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, receiverKey, pod)).To(Succeed())
		pod.Status.Phase = corev1.PodRunning
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		reconcileReceiver()

		createdReceiver := &radiov1beta1.HackRFReceiver{}
		Expect(k8sClient.Get(ctx, receiverKey, createdReceiver)).To(Succeed())
		Expect(createdReceiver.Status.State).To(Equal(radiov1beta1.HackRFStateRunning))
		ready := meta.FindStatusCondition(createdReceiver.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionTrue))
		Expect(ready.Reason).To(Equal(hackRFPodRunningReason))

		pod.Status.Phase = corev1.PodFailed
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		reconcileReceiver()

		Expect(k8sClient.Get(ctx, receiverKey, createdReceiver)).To(Succeed())
		Expect(createdReceiver.Status.State).To(Equal(radiov1beta1.HackRFStateFailed))
		ready = meta.FindStatusCondition(createdReceiver.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal(radiov1beta1.PodFailedReason))
	})

	It("does nothing when the receiver no longer exists", func() {
		reconcileReceiver()
	})
})
