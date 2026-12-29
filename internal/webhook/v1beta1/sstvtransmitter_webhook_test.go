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

package v1beta1

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
)

var _ = Describe("SSTVTransmitter webhook", func() {
	var obj *radiov1beta1.SSTVTransmitter

	BeforeEach(func() {
		obj = &radiov1beta1.SSTVTransmitter{
			Spec: radiov1beta1.SSTVTransmitterSpec{
				Frequency: resource.MustParse("144M"),
				Image: radiov1beta1.SSTVImageSource{
					PersistentVolumeClaim: &radiov1beta1.PersistentVolumeClaimFileSource{
						ClaimName: "sstv-images",
						Path:      "picture.png",
					},
				},
			},
		}
	})

	It("applies M1 and radio defaults", func() {
		defaulter := SSTVTransmitterCustomDefaulter{}
		Expect(defaulter.Default(context.Background(), obj)).To(Succeed())
		Expect(obj.Spec.SampleRate.Value()).To(Equal(int64(2_000_000)))
		Expect(obj.Spec.TxGain.Value()).To(Equal(int64(0)))
		Expect(obj.Spec.Mode).To(Equal(radiov1beta1.SSTVModeMartinM1))
	})

	It("accepts a valid PVC image source", func() {
		validator := SSTVTransmitterCustomValidator{}
		_, err := validator.ValidateCreate(context.Background(), obj)
		Expect(err).NotTo(HaveOccurred())
	})

	It("accepts a valid ConfigMap image source", func() {
		obj.Spec.Image = radiov1beta1.SSTVImageSource{
			ConfigMap: &corev1.ConfigMapKeySelector{
				Name: "sstv-images",
				Key:  "picture.jpg",
			},
		}
		validator := SSTVTransmitterCustomValidator{}
		_, err := validator.ValidateCreate(context.Background(), obj)
		Expect(err).NotTo(HaveOccurred())
	})

	It("rejects an unsupported mode", func() {
		obj.Spec.Mode = "robot36"
		validator := SSTVTransmitterCustomValidator{}
		_, err := validator.ValidateCreate(context.Background(), obj)
		Expect(err).To(HaveOccurred())
	})

	It("rejects invalid radio settings", func() {
		sampleRate := resource.MustParse("1M")
		txGain := resource.MustParse("48")
		obj.Spec.SampleRate = &sampleRate
		obj.Spec.TxGain = &txGain
		validator := SSTVTransmitterCustomValidator{}
		_, err := validator.ValidateCreate(context.Background(), obj)
		Expect(err).To(HaveOccurred())
	})

	It("requires exactly one image source", func() {
		obj.Spec.Image = radiov1beta1.SSTVImageSource{}
		validator := SSTVTransmitterCustomValidator{}
		_, err := validator.ValidateCreate(context.Background(), obj)
		Expect(err).To(HaveOccurred())
	})

	It("rejects image paths outside the volume", func() {
		obj.Spec.Image.PersistentVolumeClaim.Path = "../picture.png"
		validator := SSTVTransmitterCustomValidator{}
		_, err := validator.ValidateCreate(context.Background(), obj)
		Expect(err).To(HaveOccurred())
	})
})
