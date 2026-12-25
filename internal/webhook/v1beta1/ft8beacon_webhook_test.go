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
	"k8s.io/apimachinery/pkg/api/resource"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
)

var _ = Describe("FT8Beacon Webhook", func() {
	var (
		obj       *radiov1beta1.FT8Beacon
		validator FT8BeaconCustomValidator
		defaulter FT8BeaconCustomDefaulter
	)

	BeforeEach(func() {
		obj = &radiov1beta1.FT8Beacon{
			Spec: radiov1beta1.FT8BeaconSpec{
				Frequency:   resource.MustParse("144M"),
				Callsign:    "K1ABC",
				GridLocator: "FN42",
			},
		}
		validator = FT8BeaconCustomValidator{}
		defaulter = FT8BeaconCustomDefaulter{}
	})

	It("applies API defaults", func() {
		Expect(defaulter.Default(context.Background(), obj)).To(Succeed())
		Expect(obj.Spec.Message).To(Equal(radiov1beta1.FT8BeaconMessageCQ))
		Expect(obj.Spec.SampleRate.Value()).To(Equal(int64(2_000_000)))
		Expect(obj.Spec.TxGain.Value()).To(Equal(int64(0)))
		Expect(obj.Spec.AudioFrequency).NotTo(BeNil())
		Expect(*obj.Spec.AudioFrequency).To(Equal(int32(1500)))
	})

	It("accepts a valid CQ beacon", func() {
		warnings, err := validator.ValidateCreate(context.Background(), obj)
		Expect(err).NotTo(HaveOccurred())
		Expect(warnings).To(BeEmpty())
	})

	It("rejects a QSO without recipient and report", func() {
		obj.Spec.Message = radiov1beta1.FT8BeaconMessageQSO
		_, err := validator.ValidateCreate(context.Background(), obj)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("recipientCallsign"))
		Expect(err.Error()).To(ContainSubstring("report"))
	})

	It("rejects RR73 without a recipient", func() {
		obj.Spec.Message = radiov1beta1.FT8BeaconMessageRR73
		_, err := validator.ValidateUpdate(context.Background(), obj.DeepCopy(), obj)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("recipientCallsign"))
	})

	It("accepts a complete QSO", func() {
		obj.Spec.Message = radiov1beta1.FT8BeaconMessageQSO
		obj.Spec.RecipientCallsign = "W9XYZ"
		obj.Spec.Report = "-10"
		_, err := validator.ValidateCreate(context.Background(), obj)
		Expect(err).NotTo(HaveOccurred())
	})

	It("rejects a six-character grid locator", func() {
		obj.Spec.GridLocator = "FN42AB"
		_, err := validator.ValidateCreate(context.Background(), obj)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("gridLocator"))
	})

	It("rejects invalid radio ranges", func() {
		sampleRate := resource.MustParse("1M")
		audioFrequency := int32(50)
		obj.Spec.SampleRate = &sampleRate
		obj.Spec.AudioFrequency = &audioFrequency
		_, err := validator.ValidateCreate(context.Background(), obj)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("sampleRate"))
		Expect(err.Error()).To(ContainSubstring("audioFrequency"))
	})
})
