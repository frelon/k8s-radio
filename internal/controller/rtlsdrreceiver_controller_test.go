package controller

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	radiov1 "github.com/frelon/k8s-radio/api/v1beta1"
)

var _ = Describe("RtlSdrReceiver controller", func() {
	const (
		ReceiverName      = "test-receiver"
		ReceiverNamespace = "default"

		receiverAPIVersion = "radio.frelon.se/v1"
		receiverKind       = "RtlSdrReceiver"

		DefaultImageReceiverName = "test-receiver-default-image"
		PendingReceiverName      = "test-receiver-pending"

		timeout  = time.Second * 10
		duration = time.Second * 10
		interval = time.Millisecond * 250
	)

	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(radiov1.AddToScheme(scheme))

	Context("When updating RtlSdrReceiver Status", func() {
		It("Should successfully create a new RtlSdrReceiver", func(ctx SpecContext) {
			By("By creating a new RtlSdrReceiver")

			freq, err := resource.ParseQuantity("101.9M")
			Expect(err).To(Succeed())

			port := int32(1212)

			recv := &radiov1.RtlSdrReceiver{
				APIVersion: receiverAPIVersion,
				Kind:       receiverKind,
				Name:       ReceiverName,
				Namespace:  ReceiverNamespace,
				Spec: radiov1.RtlSdrReceiverSpec{
					Version: radiov1.V3,
					ContainerPort: &corev1.ContainerPort{
						ContainerPort: port,
					},
					Frequency: &freq,
				},
			}

			Expect(k8sClient.Create(ctx, recv)).Should(Succeed())

			receiverLookupKey := types.NamespacedName{Name: ReceiverName, Namespace: ReceiverNamespace}
			createdReceiver := &radiov1.RtlSdrReceiver{}
			Eventually(func() bool {
				err := k8sClient.Get(ctx, receiverLookupKey, createdReceiver)
				return err == nil
			}, timeout, interval).Should(BeTrue())

			Expect(createdReceiver.Spec.Version).Should(Equal(radiov1.V3))
			Expect(createdReceiver.Spec.Frequency.String()).Should(Equal("101900k"))
			Expect(createdReceiver.Spec.ContainerPort.ContainerPort).Should(Equal(port))
			Expect(createdReceiver.Status.State).Should(BeEmpty())

			By("By checking the RtlSdrReceiver has no active Pod")
			Consistently(func() (bool, error) {
				err := k8sClient.Get(ctx, receiverLookupKey, createdReceiver)
				if err != nil {
					return false, err
				}
				return createdReceiver.Status.Pod == nil, nil
			}, duration, interval).Should(BeTrue())

			By("By running reconciler")
			reconciler := RtlSdrReceiverReconciler{
				Client: k8sClient,
				Scheme: scheme,
				Image:  "test-image",
			}
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: receiverLookupKey})
			Expect(err).To(Succeed())

			pod := &corev1.Pod{}
			Expect(k8sClient.Get(ctx, receiverLookupKey, pod)).To(Succeed())
			Expect(pod.Spec.Containers[0].Args).To(ContainElement("101900000"))

			// By("By checking that the RtlSdrReceiver has the correct pod reference")
			// Eventually(func() (string, error) {
			// 	err := k8sClient.Get(ctx, receiverLookupKey, createdReceiver)
			// 	if err != nil {
			// 		return "", err
			// 	}

			// 	if createdReceiver.Status.Pod == nil {
			// 		return "", nil
			// 	}

			// 	return createdReceiver.Status.Pod.Name, nil
			// }, timeout, interval).Should(Equal(ReceiverName))
		})
	})

	Context("When creating the RtlSdrReceiver Pod", func() {
		It("Should use the default image when no image is configured", func(ctx SpecContext) {
			By("By creating a new RtlSdrReceiver")

			recv := &radiov1.RtlSdrReceiver{
				APIVersion: receiverAPIVersion,
				Kind:       receiverKind,
				Name:       DefaultImageReceiverName,
				Namespace:  ReceiverNamespace,
				Spec: radiov1.RtlSdrReceiverSpec{
					Version: radiov1.V3,
				},
			}
			Expect(k8sClient.Create(ctx, recv)).Should(Succeed())

			receiverLookupKey := types.NamespacedName{Name: DefaultImageReceiverName, Namespace: ReceiverNamespace}

			By("By running the reconciler without a configured image")
			reconciler := RtlSdrReceiverReconciler{
				Client:             k8sClient,
				Scheme:             scheme,
				SupplementalGroups: []int64{462},
			}
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: receiverLookupKey})
			Expect(err).To(Succeed())

			By("By checking that the Pod uses the default image")
			pod := &corev1.Pod{}
			Expect(k8sClient.Get(ctx, receiverLookupKey, pod)).Should(Succeed())
			Expect(pod.Spec.Containers).To(HaveLen(1))
			Expect(pod.Spec.Containers[0].Image).Should(Equal(RtlSdrDefaultImage))
			securityContext := pod.Spec.Containers[0].SecurityContext
			Expect(securityContext).NotTo(BeNil())
			Expect(securityContext.RunAsUser).NotTo(BeNil())
			Expect(*securityContext.RunAsUser).To(Equal(int64(65532)))
			Expect(securityContext.RunAsNonRoot).NotTo(BeNil())
			Expect(*securityContext.RunAsNonRoot).To(BeTrue())
			Expect(securityContext.ReadOnlyRootFilesystem).NotTo(BeNil())
			Expect(*securityContext.ReadOnlyRootFilesystem).To(BeTrue())
			Expect(securityContext.AllowPrivilegeEscalation).NotTo(BeNil())
			Expect(*securityContext.AllowPrivilegeEscalation).To(BeFalse())
			Expect(securityContext.Capabilities).NotTo(BeNil())
			Expect(securityContext.Capabilities.Drop).To(Equal([]corev1.Capability{"ALL"}))
			Expect(pod.Spec.SecurityContext).NotTo(BeNil())
			Expect(pod.Spec.SecurityContext.SupplementalGroups).To(Equal([]int64{462}))

			By("By checking that the receiver status references the Pod")
			createdReceiver := &radiov1.RtlSdrReceiver{}
			Expect(k8sClient.Get(ctx, receiverLookupKey, createdReceiver)).Should(Succeed())
			Expect(createdReceiver.Status.Pod).ShouldNot(BeNil())
			Expect(createdReceiver.Status.Pod.Name).Should(Equal(DefaultImageReceiverName))
			Expect(createdReceiver.Status.Pod.UID).ShouldNot(BeEmpty())
		})

		It("Should write a valid state when the Pod already exists and is pending", func(ctx SpecContext) {
			By("By creating a new RtlSdrReceiver")

			recv := &radiov1.RtlSdrReceiver{
				APIVersion: receiverAPIVersion,
				Kind:       receiverKind,
				Name:       PendingReceiverName,
				Namespace:  ReceiverNamespace,
				Spec: radiov1.RtlSdrReceiverSpec{
					Version: radiov1.V3,
				},
			}
			Expect(k8sClient.Create(ctx, recv)).Should(Succeed())

			receiverLookupKey := types.NamespacedName{Name: PendingReceiverName, Namespace: ReceiverNamespace}

			By("By creating a pending Pod before the reconciler runs")
			pod := &corev1.Pod{
				Name:      PendingReceiverName,
				Namespace: ReceiverNamespace,
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name:  "receiver",
							Image: RtlSdrDefaultImage,
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, pod)).Should(Succeed())
			pod.Status.Phase = corev1.PodPending
			Expect(k8sClient.Status().Update(ctx, pod)).Should(Succeed())

			By("By running the reconciler without a configured image")
			reconciler := RtlSdrReceiverReconciler{
				Client: k8sClient,
				Scheme: scheme,
			}
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: receiverLookupKey})
			Expect(err).To(Succeed())

			By("By checking that the receiver state is Waiting")
			createdReceiver := &radiov1.RtlSdrReceiver{}
			Expect(k8sClient.Get(ctx, receiverLookupKey, createdReceiver)).Should(Succeed())
			Expect(createdReceiver.Status.State).Should(Equal(radiov1.StateWaiting))
		})
	})
})
