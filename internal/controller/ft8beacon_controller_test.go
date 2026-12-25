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

var _ = Describe("FT8Beacon controller", func() {
	const (
		beaconName      = "test-ft8-beacon"
		beaconNamespace = "default"
	)

	ctx := context.Background()
	beaconKey := types.NamespacedName{Name: beaconName, Namespace: beaconNamespace}
	modulatorKey := types.NamespacedName{Name: beaconName + ft8BeaconModulatorSuffix, Namespace: beaconNamespace}
	beacon := &radiov1beta1.FT8Beacon{}
	reconciler := &FT8BeaconReconciler{}

	reconcileBeacon := func() {
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: beaconKey})
		Expect(err).NotTo(HaveOccurred())
	}

	BeforeEach(func() {
		audioFrequency := int32(1500)
		sampleRate := resource.MustParse("2M")
		txGain := resource.MustParse("14")
		beacon = &radiov1beta1.FT8Beacon{
			Name: beaconName, Namespace: beaconNamespace,
			Spec: radiov1beta1.FT8BeaconSpec{
				Frequency:      resource.MustParse("144M"),
				Callsign:       "K1ABC",
				GridLocator:    "FN42",
				Message:        radiov1beta1.FT8BeaconMessageCQ,
				SampleRate:     &sampleRate,
				TxGain:         &txGain,
				AudioFrequency: &audioFrequency,
			},
		}
		Expect(k8sClient.Create(ctx, beacon)).To(Succeed())
		reconciler = &FT8BeaconReconciler{
			Client: k8sClient,
			Scheme: k8sClient.Scheme(),
			Image:  "ft8beacon:test",
		}
	})

	AfterEach(func() {
		for _, object := range []client.Object{
			&radiov1beta1.FT8Beacon{Name: beaconName, Namespace: beaconNamespace},
			&radiov1beta1.HackRFTransmitter{Name: beaconName, Namespace: beaconNamespace},
			&corev1.Service{Name: beaconName, Namespace: beaconNamespace},
			&corev1.Pod{Name: beaconName, Namespace: beaconNamespace},
			&corev1.Pod{Name: beaconName + ft8BeaconModulatorSuffix, Namespace: beaconNamespace},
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
		Expect(transmitter.Spec.Source.Stream.ContainerPort.ContainerPort).To(Equal(ft8BeaconStreamPort))
		owner := metav1.GetControllerOf(transmitter)
		Expect(owner).NotTo(BeNil())
		Expect(owner.Kind).To(Equal("FT8Beacon"))
		Expect(owner.UID).To(Equal(beacon.UID))

		service := &corev1.Service{}
		Expect(k8sClient.Get(ctx, beaconKey, service)).To(Succeed())
		Expect(service.Spec.Selector).To(HaveKeyWithValue("app.kubernetes.io/instance", beaconName))
		Expect(service.Spec.Ports).To(HaveLen(1))
		Expect(service.Spec.Ports[0].Port).To(Equal(ft8BeaconStreamPort))

		modulator := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, modulatorKey, modulator)).To(Succeed())
		Expect(modulator.Spec.Containers).To(HaveLen(1))
		container := modulator.Spec.Containers[0]
		Expect(container.Image).To(Equal("ft8beacon:test"))
		Expect(container.Command).To(Equal([]string{"/usr/local/bin/ft8-beacon"}))
		Expect(container.Args).To(Equal([]string{
			"--message", "CQ K1ABC FN42",
			"--sample-rate", "2000000",
			"--audio-frequency", "1500",
			"--host", "test-ft8-beacon.default.svc",
			"--port", "1234",
		}))
		Expect(container.SecurityContext.RunAsNonRoot).NotTo(BeNil())
		Expect(*container.SecurityContext.RunAsNonRoot).To(BeTrue())
		Expect(container.SecurityContext.ReadOnlyRootFilesystem).NotTo(BeNil())
		Expect(*container.SecurityContext.ReadOnlyRootFilesystem).To(BeTrue())
		owner = metav1.GetControllerOf(modulator)
		Expect(owner).NotTo(BeNil())
		Expect(owner.Kind).To(Equal("FT8Beacon"))

		createdBeacon := &radiov1beta1.FT8Beacon{}
		Expect(k8sClient.Get(ctx, beaconKey, createdBeacon)).To(Succeed())
		Expect(createdBeacon.Status.State).To(Equal(radiov1beta1.FT8BeaconStateWaiting))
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

		// A steady-state reconciliation must not replace the Pod.
		reconcileBeacon()
		Expect(k8sClient.Get(ctx, beaconKey, pod)).To(Succeed())

		createdBeacon := &radiov1beta1.FT8Beacon{}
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
		createdBeacon := &radiov1beta1.FT8Beacon{}
		Expect(k8sClient.Get(ctx, beaconKey, createdBeacon)).To(Succeed())
		Expect(createdBeacon.Status.State).To(Equal(radiov1beta1.FT8BeaconStateRunning))
		ready := meta.FindStatusCondition(createdBeacon.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionTrue))
		Expect(ready.Reason).To(Equal(ft8BeaconRunningReason))
	})
})

func TestConfigForFT8Beacon(t *testing.T) {
	audioFrequency := int32(1500)
	base := radiov1beta1.FT8BeaconSpec{
		Frequency:      resource.MustParse("144M"),
		Callsign:       "k1abc",
		GridLocator:    "fn42",
		AudioFrequency: &audioFrequency,
	}

	tests := []struct {
		name    string
		mutate  func(*radiov1beta1.FT8BeaconSpec)
		message string
	}{
		{name: "CQ defaults", message: "CQ K1ABC FN42"},
		{name: "QSO", mutate: func(spec *radiov1beta1.FT8BeaconSpec) {
			spec.Message = radiov1beta1.FT8BeaconMessageQSO
			spec.RecipientCallsign = "w9xyz"
			spec.Report = "-10"
		}, message: "K1ABC W9XYZ -10"},
		{name: "RR73", mutate: func(spec *radiov1beta1.FT8BeaconSpec) {
			spec.Message = radiov1beta1.FT8BeaconMessageRR73
			spec.RecipientCallsign = "W9XYZ"
		}, message: "W9XYZ K1ABC RR73"},
		{name: "73", mutate: func(spec *radiov1beta1.FT8BeaconSpec) {
			spec.Message = radiov1beta1.FT8BeaconMessage73
			spec.RecipientCallsign = "W9XYZ"
		}, message: "W9XYZ K1ABC 73"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			spec := base
			if test.mutate != nil {
				test.mutate(&spec)
			}
			config, err := configForFT8Beacon(spec)
			if err != nil {
				t.Fatalf("configForFT8Beacon() error = %v", err)
			}
			if config.message != test.message {
				t.Fatalf("message = %q, want %q", config.message, test.message)
			}
			if config.sampleRate != ft8BeaconDefaultSampleRate {
				t.Fatalf("sample rate = %d, want %d", config.sampleRate, ft8BeaconDefaultSampleRate)
			}
		})
	}
}

func TestConfigForFT8BeaconRejectsIncompleteMessages(t *testing.T) {
	spec := radiov1beta1.FT8BeaconSpec{
		Frequency:   resource.MustParse("144M"),
		Callsign:    "K1ABC",
		GridLocator: "FN42",
		Message:     radiov1beta1.FT8BeaconMessageQSO,
	}
	if _, err := configForFT8Beacon(spec); err == nil {
		t.Fatal("expected QSO without recipient and report to fail")
	}
}
