package controller

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
)

var _ = Describe("CWBeacon controller", func() {
	const (
		beaconName      = "test-cw-beacon"
		beaconNamespace = "default"
	)

	ctx := context.Background()
	beaconKey := types.NamespacedName{Name: beaconName, Namespace: beaconNamespace}
	modulatorKey := types.NamespacedName{Name: beaconName + cwBeaconModulatorSuffix, Namespace: beaconNamespace}
	beacon := &radiov1beta1.CWBeacon{}
	reconciler := &CWBeaconReconciler{}

	reconcileBeacon := func() {
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: beaconKey})
		Expect(err).NotTo(HaveOccurred())
	}

	BeforeEach(func() {
		audioFrequency := int32(700)
		wordsPerMinute := int32(20)
		sampleRate := resource.MustParse("2M")
		txGain := resource.MustParse("14")
		beacon = &radiov1beta1.CWBeacon{
			Name: beaconName, Namespace: beaconNamespace,
			Spec: radiov1beta1.CWBeaconSpec{
				Frequency:      resource.MustParse("144M"),
				Message:        "CQ K1ABC",
				SampleRate:     &sampleRate,
				TxGain:         &txGain,
				AudioFrequency: &audioFrequency,
				WordsPerMinute: &wordsPerMinute,
			},
		}
		Expect(k8sClient.Create(ctx, beacon)).To(Succeed())
		reconciler = &CWBeaconReconciler{
			Client: k8sClient,
			Scheme: k8sClient.Scheme(),
			Image:  "cwbeacon:test",
		}
	})

	AfterEach(func() {
		for _, object := range []client.Object{
			&radiov1beta1.CWBeacon{Name: beaconName, Namespace: beaconNamespace},
			&radiov1beta1.HackRFTransmitter{Name: beaconName, Namespace: beaconNamespace},
			&corev1.Service{Name: beaconName, Namespace: beaconNamespace},
			&corev1.Pod{Name: beaconName, Namespace: beaconNamespace},
			&corev1.Pod{Name: beaconName + cwBeaconModulatorSuffix, Namespace: beaconNamespace},
		} {
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, object))).To(Succeed())
		}
	})

	It("creates an owned transmitter, stream Service, and modulator Pod", func() {
		reconcileBeacon()

		transmitter := &radiov1beta1.HackRFTransmitter{}
		Expect(k8sClient.Get(ctx, beaconKey, transmitter)).To(Succeed())
		Expect(transmitter.Spec.Frequency.Value()).To(Equal(int64(144_000_000)))
		Expect(transmitter.Spec.SampleRate.Value()).To(Equal(int64(2_000_000)))
		Expect(transmitter.Spec.TxGain.Value()).To(Equal(int64(14)))
		Expect(transmitter.Spec.Source.Stream).NotTo(BeNil())
		Expect(transmitter.Spec.Source.Stream.ContainerPort.ContainerPort).To(Equal(cwBeaconStreamPort))
		owner := metav1.GetControllerOf(transmitter)
		Expect(owner).NotTo(BeNil())
		Expect(owner.Kind).To(Equal("CWBeacon"))
		Expect(owner.UID).To(Equal(beacon.UID))

		service := &corev1.Service{}
		Expect(k8sClient.Get(ctx, beaconKey, service)).To(Succeed())
		Expect(service.Spec.Selector).To(HaveKeyWithValue("app.kubernetes.io/instance", beaconName))
		Expect(service.Spec.Ports).To(HaveLen(1))
		Expect(service.Spec.Ports[0].Port).To(Equal(cwBeaconStreamPort))

		modulator := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, modulatorKey, modulator)).To(Succeed())
		Expect(modulator.Spec.Containers).To(HaveLen(1))
		container := modulator.Spec.Containers[0]
		Expect(container.Image).To(Equal("cwbeacon:test"))
		Expect(container.Command).To(Equal([]string{"/usr/local/bin/cw-beacon"}))
		Expect(container.Args).To(Equal([]string{
			"--message", "CQ K1ABC",
			"--sample-rate", "2000000",
			"--audio-frequency", "700",
			"--words-per-minute", "20",
			"--host", "test-cw-beacon.default.svc",
			"--port", "1234",
		}))
		Expect(container.SecurityContext.RunAsNonRoot).NotTo(BeNil())
		Expect(*container.SecurityContext.RunAsNonRoot).To(BeTrue())
		Expect(container.SecurityContext.ReadOnlyRootFilesystem).NotTo(BeNil())
		Expect(*container.SecurityContext.ReadOnlyRootFilesystem).To(BeTrue())
		owner = metav1.GetControllerOf(modulator)
		Expect(owner).NotTo(BeNil())
		Expect(owner.Kind).To(Equal("CWBeacon"))

		createdBeacon := &radiov1beta1.CWBeacon{}
		Expect(k8sClient.Get(ctx, beaconKey, createdBeacon)).To(Succeed())
		Expect(createdBeacon.Status.State).To(Equal(radiov1beta1.CWBeaconStateWaiting))
		Expect(createdBeacon.Status.Transmitter).NotTo(BeNil())
		Expect(createdBeacon.Status.Modulator).NotTo(BeNil())
		ready := meta.FindStatusCondition(createdBeacon.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))

		reconcileBeacon()
		podList := &corev1.PodList{}
		Expect(k8sClient.List(ctx, podList, client.InNamespace(beaconNamespace))).To(Succeed())
		ownedModulators := 0
		for i := range podList.Items {
			if metav1.IsControlledBy(&podList.Items[i], createdBeacon) && podList.Items[i].Name == modulatorKey.Name {
				ownedModulators++
			}
		}
		Expect(ownedModulators).To(Equal(1))
	})

	It("recreates the transmitter Pod when radio settings change", func() {
		reconcileBeacon()
		transmitterReconciler := &HackRFTransmitterReconciler{
			Client: k8sClient,
			Scheme: k8sClient.Scheme(),
			Image:  "hackrf:test",
		}
		_, err := transmitterReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: beaconKey})
		Expect(err).NotTo(HaveOccurred())

		pod := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, beaconKey, pod)).To(Succeed())
		Expect(pod.Spec.Containers[0].Args).To(ContainElement("144000000"))

		reconcileBeacon()
		Expect(k8sClient.Get(ctx, beaconKey, pod)).To(Succeed())

		createdBeacon := &radiov1beta1.CWBeacon{}
		Expect(k8sClient.Get(ctx, beaconKey, createdBeacon)).To(Succeed())
		createdBeacon.Spec.Frequency = resource.MustParse("145M")
		Expect(k8sClient.Update(ctx, createdBeacon)).To(Succeed())
		reconcileBeacon()
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, beaconKey, pod))).To(BeTrue())

		_, err = transmitterReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: beaconKey})
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, beaconKey, pod)).To(Succeed())
		Expect(pod.Spec.Containers[0].Args).To(ContainElement("145000000"))
	})

	It("recreates the modulator when the message changes", func() {
		reconcileBeacon()
		modulator := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, modulatorKey, modulator)).To(Succeed())

		createdBeacon := &radiov1beta1.CWBeacon{}
		Expect(k8sClient.Get(ctx, beaconKey, createdBeacon)).To(Succeed())
		createdBeacon.Spec.Message = "73 K1ABC"
		Expect(k8sClient.Update(ctx, createdBeacon)).To(Succeed())
		reconcileBeacon()
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, modulatorKey, modulator))).To(BeTrue())

		reconcileBeacon()
		Expect(k8sClient.Get(ctx, modulatorKey, modulator)).To(Succeed())
		Expect(modulator.Spec.Containers[0].Args).To(ContainElement("73 K1ABC"))
	})

	It("reports Running when the transmitter and modulator are running", func() {
		reconcileBeacon()

		transmitter := &radiov1beta1.HackRFTransmitter{}
		Expect(k8sClient.Get(ctx, beaconKey, transmitter)).To(Succeed())
		transmitter.Status.State = radiov1beta1.HackRFTransmitterStateRunning
		Expect(k8sClient.Status().Update(ctx, transmitter)).To(Succeed())

		modulator := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, modulatorKey, modulator)).To(Succeed())
		modulator.Status.Phase = corev1.PodRunning
		Expect(k8sClient.Status().Update(ctx, modulator)).To(Succeed())

		reconcileBeacon()
		createdBeacon := &radiov1beta1.CWBeacon{}
		Expect(k8sClient.Get(ctx, beaconKey, createdBeacon)).To(Succeed())
		Expect(createdBeacon.Status.State).To(Equal(radiov1beta1.CWBeaconStateRunning))
		ready := meta.FindStatusCondition(createdBeacon.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionTrue))
		Expect(ready.Reason).To(Equal(cwBeaconRunningReason))
	})
})

func TestConfigForCWBeacon(t *testing.T) {
	config, err := configForCWBeacon(radiov1beta1.CWBeaconSpec{
		Frequency: resource.MustParse("144M"),
		Message:   "cq k1abc",
	})
	if err != nil {
		t.Fatalf("configForCWBeacon() error = %v", err)
	}
	if config.message != "cq k1abc" {
		t.Errorf("message = %q, want %q", config.message, "cq k1abc")
	}
	if config.sampleRate != cwBeaconDefaultSampleRate || config.txGain != cwBeaconDefaultTxGain {
		t.Errorf("radio defaults = sampleRate %d, txGain %d", config.sampleRate, config.txGain)
	}
	if config.audioFrequency != cwBeaconDefaultAudioFrequency || config.wordsPerMinute != cwBeaconDefaultWordsPerMinute {
		t.Errorf("CW defaults = audioFrequency %d, wordsPerMinute %d", config.audioFrequency, config.wordsPerMinute)
	}
}

func TestConfigForCWBeaconRejectsInvalidMessages(t *testing.T) {
	for _, message := range []string{" ", "CQ ☃"} {
		_, err := configForCWBeacon(radiov1beta1.CWBeaconSpec{
			Frequency: resource.MustParse("144M"),
			Message:   message,
		})
		if err == nil {
			t.Errorf("expected message %q to fail", message)
		}
	}
}
