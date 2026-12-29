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

var _ = Describe("SSTVTransmitter controller", func() {
	const (
		transmitterName      = "test-sstv-transmitter"
		transmitterNamespace = "default"
	)

	ctx := context.Background()
	transmitterKey := types.NamespacedName{Name: transmitterName, Namespace: transmitterNamespace}
	modulatorKey := types.NamespacedName{Name: transmitterName + sstvTransmitterModulatorSuffix, Namespace: transmitterNamespace}
	transmitterCR := &radiov1beta1.SSTVTransmitter{}
	reconciler := &SSTVTransmitterReconciler{}

	reconcileTransmitter := func() {
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: transmitterKey})
		Expect(err).NotTo(HaveOccurred())
	}

	BeforeEach(func() {
		sampleRate := resource.MustParse("2M")
		txGain := resource.MustParse("14")
		transmitterCR = &radiov1beta1.SSTVTransmitter{
			Name: transmitterName, Namespace: transmitterNamespace,
			Spec: radiov1beta1.SSTVTransmitterSpec{
				Frequency:  resource.MustParse("144M"),
				SampleRate: &sampleRate,
				TxGain:     &txGain,
				Mode:       radiov1beta1.SSTVModeMartinM1,
				Image: radiov1beta1.SSTVImageSource{
					PersistentVolumeClaim: &radiov1beta1.PersistentVolumeClaimFileSource{
						ClaimName: "sstv-images",
						Path:      "picture.png",
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, transmitterCR)).To(Succeed())
		reconciler = &SSTVTransmitterReconciler{
			Client: k8sClient,
			Scheme: k8sClient.Scheme(),
			Image:  "sstvtransmitter:test",
		}
	})

	AfterEach(func() {
		for _, object := range []client.Object{
			&radiov1beta1.SSTVTransmitter{Name: transmitterName, Namespace: transmitterNamespace},
			&radiov1beta1.HackRFTransmitter{Name: transmitterName, Namespace: transmitterNamespace},
			&corev1.Service{Name: transmitterName, Namespace: transmitterNamespace},
			&corev1.Pod{Name: transmitterName, Namespace: transmitterNamespace},
			&corev1.Pod{Name: modulatorKey.Name, Namespace: modulatorKey.Namespace},
		} {
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, object))).To(Succeed())
		}
	})

	It("creates an owned transmitter, stream Service, and image modulator Pod", func() {
		reconcileTransmitter()

		transmitter := &radiov1beta1.HackRFTransmitter{}
		Expect(k8sClient.Get(ctx, transmitterKey, transmitter)).To(Succeed())
		Expect(transmitter.Spec.Frequency.Value()).To(Equal(int64(144_000_000)))
		Expect(transmitter.Spec.SampleRate.Value()).To(Equal(int64(2_000_000)))
		Expect(transmitter.Spec.TxGain.Value()).To(Equal(int64(14)))
		Expect(transmitter.Spec.Source.Stream).NotTo(BeNil())
		Expect(transmitter.Spec.Source.Stream.ContainerPort.ContainerPort).To(Equal(sstvTransmitterStreamPort))
		owner := metav1.GetControllerOf(transmitter)
		Expect(owner).NotTo(BeNil())
		Expect(owner.Kind).To(Equal("SSTVTransmitter"))
		Expect(owner.UID).To(Equal(transmitterCR.UID))

		service := &corev1.Service{}
		Expect(k8sClient.Get(ctx, transmitterKey, service)).To(Succeed())
		Expect(service.Spec.Selector).To(HaveKeyWithValue("app.kubernetes.io/instance", transmitterName))
		Expect(service.Spec.Ports).To(HaveLen(1))
		Expect(service.Spec.Ports[0].Port).To(Equal(sstvTransmitterStreamPort))

		modulator := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, modulatorKey, modulator)).To(Succeed())
		Expect(modulator.Spec.Containers).To(HaveLen(1))
		container := modulator.Spec.Containers[0]
		Expect(container.Image).To(Equal("sstvtransmitter:test"))
		Expect(container.Command).To(Equal([]string{"/usr/local/bin/sstv-transmitter"}))
		Expect(container.Args).To(Equal([]string{
			"--mode", "martin-m1",
			"--sample-rate", "2000000",
			"--image", "/images/picture.png",
			"--host", "test-sstv-transmitter.default.svc",
			"--port", "1234",
		}))
		Expect(container.SecurityContext.RunAsNonRoot).NotTo(BeNil())
		Expect(*container.SecurityContext.RunAsNonRoot).To(BeTrue())
		Expect(container.SecurityContext.ReadOnlyRootFilesystem).NotTo(BeNil())
		Expect(*container.SecurityContext.ReadOnlyRootFilesystem).To(BeTrue())
		Expect(container.VolumeMounts).To(HaveLen(1))
		Expect(container.VolumeMounts[0].MountPath).To(Equal(sstvTransmitterImageMountDir))
		Expect(container.VolumeMounts[0].ReadOnly).To(BeTrue())
		Expect(modulator.Spec.Volumes).To(HaveLen(1))
		Expect(modulator.Spec.Volumes[0].PersistentVolumeClaim.ClaimName).To(Equal("sstv-images"))
		Expect(modulator.Spec.Volumes[0].PersistentVolumeClaim.ReadOnly).To(BeTrue())
		owner = metav1.GetControllerOf(modulator)
		Expect(owner).NotTo(BeNil())
		Expect(owner.Kind).To(Equal("SSTVTransmitter"))

		created := &radiov1beta1.SSTVTransmitter{}
		Expect(k8sClient.Get(ctx, transmitterKey, created)).To(Succeed())
		Expect(created.Status.State).To(Equal(radiov1beta1.SSTVTransmitterStateWaiting))
		Expect(created.Status.Transmitter).NotTo(BeNil())
		Expect(created.Status.Modulator).NotTo(BeNil())
		ready := meta.FindStatusCondition(created.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))

		reconcileTransmitter()
		podList := &corev1.PodList{}
		Expect(k8sClient.List(ctx, podList, client.InNamespace(transmitterNamespace))).To(Succeed())
		ownedModulators := 0
		for i := range podList.Items {
			if metav1.IsControlledBy(&podList.Items[i], created) && podList.Items[i].Name == modulatorKey.Name {
				ownedModulators++
			}
		}
		Expect(ownedModulators).To(Equal(1))
	})

	It("reports Running when the transmitter and modulator are running", func() {
		reconcileTransmitter()
		transmitter := &radiov1beta1.HackRFTransmitter{}
		Expect(k8sClient.Get(ctx, transmitterKey, transmitter)).To(Succeed())
		transmitter.Status.State = radiov1beta1.HackRFTransmitterStateRunning
		Expect(k8sClient.Status().Update(ctx, transmitter)).To(Succeed())

		modulator := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, modulatorKey, modulator)).To(Succeed())
		modulator.Status.Phase = corev1.PodRunning
		Expect(k8sClient.Status().Update(ctx, modulator)).To(Succeed())

		reconcileTransmitter()
		created := &radiov1beta1.SSTVTransmitter{}
		Expect(k8sClient.Get(ctx, transmitterKey, created)).To(Succeed())
		Expect(created.Status.State).To(Equal(radiov1beta1.SSTVTransmitterStateRunning))
		ready := meta.FindStatusCondition(created.Status.Conditions, radiov1beta1.ReadyCondition)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionTrue))
		Expect(ready.Reason).To(Equal(sstvTransmitterRunningReason))
	})

	It("stops the modulator before replacing a stale radio Pod", func() {
		reconcileTransmitter()
		transmitterReconciler := &HackRFTransmitterReconciler{
			Client: k8sClient,
			Scheme: k8sClient.Scheme(),
			Image:  "hackrf:test",
		}
		_, err := transmitterReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: transmitterKey})
		Expect(err).NotTo(HaveOccurred())

		radioPod := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, transmitterKey, radioPod)).To(Succeed())
		created := &radiov1beta1.SSTVTransmitter{}
		Expect(k8sClient.Get(ctx, transmitterKey, created)).To(Succeed())
		created.Spec.Frequency = resource.MustParse("145M")
		Expect(k8sClient.Update(ctx, created)).To(Succeed())

		reconcileTransmitter()
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, modulatorKey, &corev1.Pod{}))).To(BeTrue())
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, transmitterKey, &corev1.Pod{}))).To(BeTrue())
	})

	It("recreates the modulator when the image source changes", func() {
		reconcileTransmitter()
		created := &radiov1beta1.SSTVTransmitter{}
		Expect(k8sClient.Get(ctx, transmitterKey, created)).To(Succeed())
		created.Spec.Image.PersistentVolumeClaim.Path = "other.jpg"
		Expect(k8sClient.Update(ctx, created)).To(Succeed())

		reconcileTransmitter()
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, modulatorKey, &corev1.Pod{}))).To(BeTrue())
		reconcileTransmitter()
		modulator := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, modulatorKey, modulator)).To(Succeed())
		Expect(modulator.Spec.Containers[0].Args).To(ContainElement("/images/other.jpg"))
	})
})

func TestConfigForSSTVTransmitter(t *testing.T) {
	spec := radiov1beta1.SSTVTransmitterSpec{
		Frequency: resource.MustParse("144M"),
		Image: radiov1beta1.SSTVImageSource{
			PersistentVolumeClaim: &radiov1beta1.PersistentVolumeClaimFileSource{
				ClaimName: "sstv-images",
				Path:      "picture.png",
			},
		},
	}
	config, err := configForSSTVTransmitter(spec)
	if err != nil {
		t.Fatalf("configForSSTVTransmitter() error = %v", err)
	}
	if config.sampleRate != sstvTransmitterDefaultSampleRate || config.txGain != sstvTransmitterDefaultTxGain {
		t.Fatalf("unexpected radio defaults: %+v", config)
	}
	if config.mode != radiov1beta1.SSTVModeMartinM1 || config.imagePath != "picture.png" {
		t.Fatalf("unexpected SSTV config: %+v", config)
	}
}

func TestConfigForSSTVTransmitterRejectsInvalidInput(t *testing.T) {
	base := radiov1beta1.SSTVTransmitterSpec{
		Frequency: resource.MustParse("144M"),
		Image: radiov1beta1.SSTVImageSource{
			PersistentVolumeClaim: &radiov1beta1.PersistentVolumeClaimFileSource{
				ClaimName: "sstv-images",
				Path:      "picture.png",
			},
		},
	}
	tests := []struct {
		name   string
		mutate func(*radiov1beta1.SSTVTransmitterSpec)
	}{
		{name: "mode", mutate: func(spec *radiov1beta1.SSTVTransmitterSpec) { spec.Mode = "robot36" }},
		{name: "sample rate", mutate: func(spec *radiov1beta1.SSTVTransmitterSpec) {
			value := resource.MustParse("1M")
			spec.SampleRate = &value
		}},
		{name: "missing image", mutate: func(spec *radiov1beta1.SSTVTransmitterSpec) { spec.Image = radiov1beta1.SSTVImageSource{} }},
		{name: "unsafe path", mutate: func(spec *radiov1beta1.SSTVTransmitterSpec) {
			spec.Image.PersistentVolumeClaim.Path = "../picture.png"
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			spec := base
			test.mutate(&spec)
			if _, err := configForSSTVTransmitter(spec); err == nil {
				t.Fatal("expected configuration validation to fail")
			}
		})
	}
}
