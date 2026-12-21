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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
)

var _ = Describe("HackRFTransmitter Webhook", func() {
	var (
		obj       *radiov1beta1.HackRFTransmitter
		oldObj    *radiov1beta1.HackRFTransmitter
		validator HackRFTransmitterCustomValidator
		defaulter HackRFTransmitterCustomDefaulter
	)

	parseQuantity := func(s string) *resource.Quantity {
		q := resource.MustParse(s)
		return &q
	}

	streamSource := func(port int32) radiov1beta1.HackRFTransmitterSource {
		return radiov1beta1.HackRFTransmitterSource{
			Stream: &radiov1beta1.StreamSource{
				ContainerPort: &corev1.ContainerPort{
					ContainerPort: port,
					Protocol:      corev1.ProtocolTCP,
				},
			},
		}
	}

	configMapSource := func() radiov1beta1.HackRFTransmitterSource {
		return radiov1beta1.HackRFTransmitterSource{
			File: &radiov1beta1.FileSource{
				ConfigMap: &corev1.ConfigMapKeySelector{
					Name: "samples",
					Key:  "beacon.iq",
				},
			},
		}
	}

	BeforeEach(func() {
		obj = &radiov1beta1.HackRFTransmitter{
			Spec: radiov1beta1.HackRFTransmitterSpec{
				Frequency:  resource.MustParse("100M"),
				SampleRate: parseQuantity("10M"),
				TxGain:     parseQuantity("14"),
				Source:     streamSource(1234),
			},
		}
		oldObj = obj.DeepCopy()
		validator = HackRFTransmitterCustomValidator{}
		defaulter = HackRFTransmitterCustomDefaulter{}
	})

	Context("When creating a HackRFTransmitter under the Defaulting Webhook", func() {
		It("should apply defaults when optional fields are omitted", func() {
			obj.Spec.SampleRate = nil
			obj.Spec.TxGain = nil

			Expect(defaulter.Default(ctx, obj)).To(Succeed())
			Expect(obj.Spec.SampleRate.Value()).To(Equal(int64(10_000_000)))
			Expect(obj.Spec.TxGain.Value()).To(Equal(int64(0)))
		})

		It("should keep explicitly set values", func() {
			Expect(defaulter.Default(ctx, obj)).To(Succeed())
			Expect(obj.Spec.SampleRate.Value()).To(Equal(int64(10_000_000)))
			Expect(obj.Spec.TxGain.Value()).To(Equal(int64(14)))
		})
	})

	Context("When creating a HackRFTransmitter under the Validating Webhook", func() {
		It("should admit a valid stream source", func() {
			warnings, err := validator.ValidateCreate(ctx, obj)
			Expect(warnings).To(BeEmpty())
			Expect(err).NotTo(HaveOccurred())
		})

		It("should admit a valid ConfigMap file source", func() {
			obj.Spec.Source = configMapSource()

			warnings, err := validator.ValidateCreate(ctx, obj)
			Expect(warnings).To(BeEmpty())
			Expect(err).NotTo(HaveOccurred())
		})

		It("should admit a valid PersistentVolumeClaim file source", func() {
			obj.Spec.Source = radiov1beta1.HackRFTransmitterSource{
				File: &radiov1beta1.FileSource{
					PersistentVolumeClaim: &radiov1beta1.PersistentVolumeClaimFileSource{
						ClaimName: "recordings",
						Path:      "recordings/cw.iq",
					},
					Repeat: true,
				},
			}

			warnings, err := validator.ValidateCreate(ctx, obj)
			Expect(warnings).To(BeEmpty())
			Expect(err).NotTo(HaveOccurred())
		})

		It("should reject frequencies outside the HackRF range", func() {
			By("rejecting frequencies below 1 MHz")
			obj.Spec.Frequency = resource.MustParse("999k")
			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.frequency"))

			By("rejecting frequencies above 6 GHz")
			obj.Spec.Frequency = resource.MustParse("7G")
			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.frequency"))
		})

		It("should reject sample rates outside the hackrf_transfer range", func() {
			obj.Spec.SampleRate = parseQuantity("1M")
			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.sampleRate"))

			obj.Spec.SampleRate = parseQuantity("21M")
			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.sampleRate"))
		})

		It("should reject TX gains outside the hackrf_transfer range", func() {
			obj.Spec.TxGain = parseQuantity("-1")
			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.txGain"))

			obj.Spec.TxGain = parseQuantity("48")
			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.txGain"))
		})

		It("should reject missing or ambiguous sources", func() {
			By("rejecting transmitters without a source")
			obj.Spec.Source = radiov1beta1.HackRFTransmitterSource{}
			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("exactly one of stream or file"))

			By("rejecting transmitters with both a source stream and file")
			obj.Spec.Source = radiov1beta1.HackRFTransmitterSource{
				Stream: streamSource(1234).Stream,
				File:   configMapSource().File,
			}
			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("exactly one of stream or file"))
		})

		It("should reject ambiguous file sample sources", func() {
			obj.Spec.Source = radiov1beta1.HackRFTransmitterSource{
				File: &radiov1beta1.FileSource{
					ConfigMap: configMapSource().File.ConfigMap,
					PersistentVolumeClaim: &radiov1beta1.PersistentVolumeClaimFileSource{
						ClaimName: "recordings",
						Path:      "cw.iq",
					},
				},
			}

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("exactly one of configMap or persistentVolumeClaim"))
		})

		It("should reject file sources without ConfigMap keys", func() {
			obj.Spec.Source = radiov1beta1.HackRFTransmitterSource{
				File: &radiov1beta1.FileSource{
					ConfigMap: &corev1.ConfigMapKeySelector{
						Name: "samples",
					},
				},
			}

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("configMap.key"))
		})

		It("should reject escaping sample file paths", func() {
			obj.Spec.Source = radiov1beta1.HackRFTransmitterSource{
				File: &radiov1beta1.FileSource{
					PersistentVolumeClaim: &radiov1beta1.PersistentVolumeClaimFileSource{
						ClaimName: "recordings",
						Path:      "../../etc/passwd",
					},
				},
			}

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("must not traverse outside the volume"))
		})

		It("should reject absolute sample file paths", func() {
			obj.Spec.Source = radiov1beta1.HackRFTransmitterSource{
				File: &radiov1beta1.FileSource{
					PersistentVolumeClaim: &radiov1beta1.PersistentVolumeClaimFileSource{
						ClaimName: "recordings",
						Path:      "/etc/passwd",
					},
				},
			}

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("relative to the volume root"))
		})

		It("should reject stream ports outside the valid range", func() {
			obj.Spec.Source = streamSource(0)
			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("containerPort"))

			obj.Spec.Source = streamSource(65536)
			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("containerPort"))
		})

		It("should admit updates of valid objects", func() {
			obj.Spec.Frequency = resource.MustParse("433.9M")

			warnings, err := validator.ValidateUpdate(ctx, oldObj, obj)
			Expect(warnings).To(BeEmpty())
			Expect(err).NotTo(HaveOccurred())

			obj.Spec.TxGain = parseQuantity("99")
			_, err = validator.ValidateUpdate(ctx, oldObj, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.txGain"))
		})

		It("should admit deletions", func() {
			warnings, err := validator.ValidateDelete(ctx, obj)
			Expect(warnings).To(BeEmpty())
			Expect(err).NotTo(HaveOccurred())
		})
	})
})
