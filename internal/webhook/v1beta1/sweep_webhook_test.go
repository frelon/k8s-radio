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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
)

var _ = Describe("Sweep Webhook", func() {
	var (
		obj       *radiov1beta1.Sweep
		oldObj    *radiov1beta1.Sweep
		validator SweepCustomValidator
		defaulter SweepCustomDefaulter
	)

	parseQuantity := func(s string) *resource.Quantity {
		q := resource.MustParse(s)
		return &q
	}

	hackrfDevice := func() radiov1beta1.SweepDevice {
		return radiov1beta1.SweepDevice{
			HackRF: &radiov1beta1.HackRFSweepDevice{},
		}
	}

	rtlSdrDevice := func() radiov1beta1.SweepDevice {
		return radiov1beta1.SweepDevice{
			RtlSdr: &radiov1beta1.RtlSdrSweepDevice{
				Version: radiov1beta1.V4,
			},
		}
	}

	BeforeEach(func() {
		obj = &radiov1beta1.Sweep{
			Spec: radiov1beta1.SweepSpec{
				Device: hackrfDevice(),
				Range: radiov1beta1.FrequencyRange{
					Start: resource.MustParse("88M"),
					Stop:  resource.MustParse("108M"),
				},
				BinWidth: parseQuantity("100k"),
			},
		}
		oldObj = obj.DeepCopy()
		validator = SweepCustomValidator{}
		defaulter = SweepCustomDefaulter{}
	})

	Context("When creating a Sweep under the Defaulting Webhook", func() {
		It("should apply defaults when optional fields are omitted", func() {
			obj.Spec.BinWidth = nil
			obj.Spec.Detection = nil
			obj.Spec.Device = hackrfDevice()
			obj.Spec.Device.HackRF.LnaGain = nil
			obj.Spec.Device.HackRF.VgaGain = nil

			Expect(defaulter.Default(ctx, obj)).To(Succeed())
			Expect(obj.Spec.BinWidth.Value()).To(Equal(int64(100_000)))
			Expect(obj.Spec.Device.HackRF.LnaGain.Value()).To(Equal(int64(32)))
			Expect(obj.Spec.Device.HackRF.VgaGain.Value()).To(Equal(int64(20)))

			Expect(obj.Spec.Detection).NotTo(BeNil())
			Expect(*obj.Spec.Detection.Threshold).To(Equal(-40.0))
			Expect(*obj.Spec.Detection.MaxSignals).To(Equal(int32(16)))
		})

		It("should keep explicitly set values", func() {
			obj.Spec.Device = radiov1beta1.SweepDevice{
				HackRF: &radiov1beta1.HackRFSweepDevice{
					LnaGain: parseQuantity("16"),
					VgaGain: parseQuantity("40"),
				},
			}
			obj.Spec.Detection = &radiov1beta1.Detection{
				Threshold:  new(-50.0),
				MaxSignals: new(int32(4)),
			}

			Expect(defaulter.Default(ctx, obj)).To(Succeed())
			Expect(obj.Spec.BinWidth.Value()).To(Equal(int64(100_000)))
			Expect(obj.Spec.Device.HackRF.LnaGain.Value()).To(Equal(int64(16)))
			Expect(obj.Spec.Device.HackRF.VgaGain.Value()).To(Equal(int64(40)))
			Expect(*obj.Spec.Detection.Threshold).To(Equal(-50.0))
			Expect(*obj.Spec.Detection.MaxSignals).To(Equal(int32(4)))
		})

		It("should apply detection defaults to a partially set detection", func() {
			obj.Spec.Detection = &radiov1beta1.Detection{Threshold: new(-60.0)}

			Expect(defaulter.Default(ctx, obj)).To(Succeed())
			Expect(*obj.Spec.Detection.Threshold).To(Equal(-60.0))
			Expect(*obj.Spec.Detection.MaxSignals).To(Equal(int32(16)))
		})
	})

	Context("When creating a Sweep under the Validating Webhook", func() {
		It("should admit a valid HackRF sweep", func() {
			warnings, err := validator.ValidateCreate(ctx, obj)
			Expect(warnings).To(BeEmpty())
			Expect(err).NotTo(HaveOccurred())
		})

		It("should admit a valid RTL-SDR sweep", func() {
			obj.Spec.Device = rtlSdrDevice()

			warnings, err := validator.ValidateCreate(ctx, obj)
			Expect(warnings).To(BeEmpty())
			Expect(err).NotTo(HaveOccurred())
		})

		It("should reject missing or ambiguous devices", func() {
			By("rejecting sweeps without a device")
			obj.Spec.Device = radiov1beta1.SweepDevice{}
			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("exactly one of hackrf or rtlSdr"))

			By("rejecting sweeps with both devices")
			obj.Spec.Device = radiov1beta1.SweepDevice{
				HackRF: hackrfDevice().HackRF,
				RtlSdr: rtlSdrDevice().RtlSdr,
			}
			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("exactly one of hackrf or rtlSdr"))
		})

		It("should reject ranges without a positive start", func() {
			obj.Spec.Range.Start = resource.MustParse("0")
			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.range.start"))
		})

		It("should reject ranges whose start is after the stop", func() {
			obj.Spec.Range = radiov1beta1.FrequencyRange{
				Start: resource.MustParse("108M"),
				Stop:  resource.MustParse("88M"),
			}
			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("must be less than range stop"))

			obj.Spec.Range = radiov1beta1.FrequencyRange{
				Start: resource.MustParse("88M"),
				Stop:  resource.MustParse("88M"),
			}
			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("must be less than range stop"))
		})

		It("should reject bin widths outside the supported range", func() {
			By("rejecting bin widths below the hackrf_sweep minimum")
			obj.Spec.BinWidth = parseQuantity("2k")
			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.binWidth"))

			By("rejecting bin widths above the rtl_power maximum")
			obj.Spec.BinWidth = parseQuantity("3M")
			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.binWidth"))
		})

		It("should reject HackRF stops above the hackrf_sweep cap", func() {
			obj.Spec.Range = radiov1beta1.FrequencyRange{
				Start: resource.MustParse("7G"),
				Stop:  resource.MustParse("7251M"),
			}
			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("7250000000 Hz"))
		})

		It("should reject HackRF gains outside hackrf_sweep steps", func() {
			By("rejecting LNA gains not in 8 dB steps")
			obj.Spec.Device.HackRF.LnaGain = parseQuantity("30")
			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.device.hackrf.lnaGain"))

			By("rejecting LNA gains above 40 dB")
			obj.Spec.Device.HackRF.LnaGain = parseQuantity("48")
			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.device.hackrf.lnaGain"))

			By("rejecting VGA gains not in 2 dB steps")
			obj.Spec.Device.HackRF.VgaGain = parseQuantity("33")
			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.device.hackrf.vgaGain"))

			By("rejecting VGA gains above 62 dB")
			obj.Spec.Device.HackRF.VgaGain = parseQuantity("64")
			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.device.hackrf.vgaGain"))
		})

		It("should reject RTL-SDR ranges outside the tuner range", func() {
			obj.Spec.Device = rtlSdrDevice()
			obj.Spec.Range = radiov1beta1.FrequencyRange{
				Start: resource.MustParse("20M"),
				Stop:  resource.MustParse("108M"),
			}
			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.device.rtlSdr"))

			obj.Spec.Range = radiov1beta1.FrequencyRange{
				Start: resource.MustParse("1G"),
				Stop:  resource.MustParse("2G"),
			}
			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.device.rtlSdr"))
		})

		It("should reject RTL-SDR gains outside the tuner range", func() {
			obj.Spec.Device = rtlSdrDevice()
			obj.Spec.Device.RtlSdr.Gain = parseQuantity("50")

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.device.rtlSdr.gain"))

			obj.Spec.Device.RtlSdr.Gain = parseQuantity("-1")
			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.device.rtlSdr.gain"))
		})

		It("should reject durations that are not positive", func() {
			obj.Spec.Duration = &metav1.Duration{Duration: 0}

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.duration"))

			obj.Spec.Duration = &metav1.Duration{Duration: -5}

			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.duration"))
		})

		It("should reject detection thresholds outside the sane range", func() {
			obj.Spec.Detection = &radiov1beta1.Detection{Threshold: new(-300.0)}

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.detection.threshold"))

			obj.Spec.Detection = &radiov1beta1.Detection{Threshold: new(200.0)}

			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.detection.threshold"))
		})

		It("should reject invalid signal caps", func() {
			obj.Spec.Detection = &radiov1beta1.Detection{MaxSignals: new(int32(0))}

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.detection.maxSignals"))

			obj.Spec.Detection = &radiov1beta1.Detection{MaxSignals: new(int32(2000))}

			_, err = validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("spec.detection.maxSignals"))
		})

		It("should admit updates of valid objects", func() {
			obj.Spec.Range = radiov1beta1.FrequencyRange{
				Start: resource.MustParse("433M"),
				Stop:  resource.MustParse("435M"),
			}

			warnings, err := validator.ValidateUpdate(ctx, oldObj, obj)
			Expect(warnings).To(BeEmpty())
			Expect(err).NotTo(HaveOccurred())

			obj.Spec.Device = radiov1beta1.SweepDevice{}
			_, err = validator.ValidateUpdate(ctx, oldObj, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("exactly one of hackrf or rtlSdr"))
		})

		It("should admit deletions", func() {
			warnings, err := validator.ValidateDelete(ctx, obj)
			Expect(warnings).To(BeEmpty())
			Expect(err).NotTo(HaveOccurred())
		})
	})
})
