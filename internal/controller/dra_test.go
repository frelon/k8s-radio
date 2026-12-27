package controller

import (
	"context"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
	draapi "github.com/frelon/k8s-radio/internal/dra"
)

var _ = Describe("DRA resource lifecycle", func() {
	const (
		name      = "dra-lifecycle"
		namespace = "default"
	)
	ctx := context.Background()
	var owner *radiov1beta1.HackRFReceiver

	BeforeEach(func() {
		owner = &radiov1beta1.HackRFReceiver{
			APIVersion: radiov1beta1.GroupVersion.String(), Kind: "HackRFReceiver",
			Name: name, Namespace: namespace,
			Spec: radiov1beta1.HackRFReceiverSpec{Frequency: resourceQuantity("100M")},
		}
		Expect(k8sClient.Create(ctx, owner)).To(Succeed())
	})

	AfterEach(func() {
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, owner))).To(Succeed())
		pod := &corev1.Pod{Name: name, Namespace: namespace}
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, pod))).To(Succeed())
		template := &resourcev1.ResourceClaimTemplate{Name: name, Namespace: namespace}
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, template))).To(Succeed())
	})

	It("replaces immutable objects when the radio configuration changes", func() {
		template, pod, err := testRadioObjects(100_000_000)
		Expect(err).NotTo(HaveOccurred())
		_, ready, err := EnsureRadioResources(ctx, k8sClient, k8sClient.Scheme(), owner, template, pod)
		Expect(err).NotTo(HaveOccurred())
		Expect(ready).To(BeTrue())

		template, pod, err = testRadioObjects(101_000_000)
		Expect(err).NotTo(HaveOccurred())
		var created *corev1.Pod
		for range 3 {
			created, ready, err = EnsureRadioResources(ctx, k8sClient, k8sClient.Scheme(), owner, template, pod)
			Expect(err).NotTo(HaveOccurred())
			if ready {
				break
			}
		}
		Expect(ready).To(BeTrue())
		Expect(created.Spec.Containers[0].Args[1]).To(Equal("101000000"))
	})

	It("waits for finalized objects to be deleted before replacement", func() {
		template, pod, err := testRadioObjects(100_000_000)
		Expect(err).NotTo(HaveOccurred())
		_, ready, err := EnsureRadioResources(ctx, k8sClient, k8sClient.Scheme(), owner, template, pod)
		Expect(err).NotTo(HaveOccurred())
		Expect(ready).To(BeTrue())

		currentPod := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, currentPod)).To(Succeed())
		currentPod.Finalizers = []string{"test.frelon.se/block-pod-delete"}
		Expect(k8sClient.Update(ctx, currentPod)).To(Succeed())
		currentTemplate := &resourcev1.ResourceClaimTemplate{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, currentTemplate)).To(Succeed())
		currentTemplate.Finalizers = []string{"test.frelon.se/block-template-delete"}
		Expect(k8sClient.Update(ctx, currentTemplate)).To(Succeed())

		template, pod, err = testRadioObjects(101_000_000)
		Expect(err).NotTo(HaveOccurred())
		_, ready, err = EnsureRadioResources(ctx, k8sClient, k8sClient.Scheme(), owner, template, pod)
		Expect(err).NotTo(HaveOccurred())
		Expect(ready).To(BeFalse())
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, &corev1.Pod{})).To(Succeed())
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, &resourcev1.ResourceClaimTemplate{})).To(Succeed())

		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, currentPod)).To(Succeed())
		currentPod.Finalizers = nil
		Expect(k8sClient.Update(ctx, currentPod)).To(Succeed())
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, currentTemplate)).To(Succeed())
		currentTemplate.Finalizers = nil
		Expect(k8sClient.Update(ctx, currentTemplate)).To(Succeed())

		var created *corev1.Pod
		for i := 0; i < 3; i++ {
			created, ready, err = EnsureRadioResources(ctx, k8sClient, k8sClient.Scheme(), owner, template, pod)
			Expect(err).NotTo(HaveOccurred())
			if ready {
				break
			}
		}
		Expect(ready).To(BeTrue())
		Expect(created.Spec.Containers[0].Args[1]).To(Equal("101000000"))
	})

	It("replaces an orphaned template without waiting for another event", func() {
		template, pod, err := testRadioObjects(100_000_000)
		Expect(err).NotTo(HaveOccurred())
		_, ready, err := EnsureRadioResources(ctx, k8sClient, k8sClient.Scheme(), owner, template, pod)
		Expect(err).NotTo(HaveOccurred())
		Expect(ready).To(BeTrue())
		Expect(k8sClient.Delete(ctx, pod)).To(Succeed())

		template, pod, err = testRadioObjects(101_000_000)
		Expect(err).NotTo(HaveOccurred())
		var created *corev1.Pod
		for range 3 {
			created, ready, err = EnsureRadioResources(ctx, k8sClient, k8sClient.Scheme(), owner, template, pod)
			Expect(err).NotTo(HaveOccurred())
			if ready {
				break
			}
		}
		Expect(ready).To(BeTrue())
		Expect(created.Spec.Containers[0].Args[1]).To(Equal("101000000"))
	})
})

func testRadioObjects(frequency int64) (*resourcev1.ResourceClaimTemplate, *corev1.Pod, error) {
	request, err := draapi.ExactRequest(draapi.DeviceTypeHackRF, draapi.Requirements{
		Frequency: &frequency,
		Receive:   true,
	})
	if err != nil {
		return nil, nil, err
	}
	template := draapi.NewResourceClaimTemplate("dra-lifecycle", "default", request)
	pod := &corev1.Pod{
		Name: "dra-lifecycle", Namespace: "default",
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "receiver", Image: "hackrf:test",
			Args: []string{"--frequency", strconv.FormatInt(frequency, 10)},
		}}},
	}
	if err := draapi.AttachRadioClaim(pod, "receiver", template.Name); err != nil {
		return nil, nil, err
	}
	return template, pod, nil
}

func resourceQuantity(value string) resource.Quantity {
	return resource.MustParse(value)
}
