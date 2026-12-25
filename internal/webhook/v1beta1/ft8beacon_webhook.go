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
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation/field"
	ctrl "sigs.k8s.io/controller-runtime"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
)

// nolint:unused
// log is for logging in this package.
var ft8beaconlog = logf.Log.WithName("ft8beacon-resource")

// SetupFT8BeaconWebhookWithManager registers the webhook for FT8Beacon in the manager.
func SetupFT8BeaconWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr, &radiov1beta1.FT8Beacon{}).
		WithValidator(&FT8BeaconCustomValidator{}).
		WithDefaulter(&FT8BeaconCustomDefaulter{}).
		Complete()
}

// +kubebuilder:webhook:path=/mutate-radio-frelon-se-v1beta1-ft8beacon,mutating=true,failurePolicy=fail,sideEffects=None,groups=radio.frelon.se,resources=ft8beacons,verbs=create;update,versions=v1beta1,name=mft8beacon-v1beta1.kb.io,admissionReviewVersions=v1

// FT8BeaconCustomDefaulter sets defaults for the FT8Beacon API.
type FT8BeaconCustomDefaulter struct{}

// Default implements webhook.CustomDefaulter.
func (d *FT8BeaconCustomDefaulter) Default(_ context.Context, obj *radiov1beta1.FT8Beacon) error {
	ft8beaconlog.Info("Defaulting for FT8Beacon", "name", obj.GetName())

	if obj.Spec.Message == "" {
		obj.Spec.Message = radiov1beta1.FT8BeaconMessageCQ
	}
	if obj.Spec.SampleRate == nil {
		obj.Spec.SampleRate = resource.NewQuantity(2_000_000, resource.DecimalSI)
	}
	if obj.Spec.TxGain == nil {
		obj.Spec.TxGain = resource.NewQuantity(0, resource.DecimalSI)
	}
	if obj.Spec.AudioFrequency == nil {
		audioFrequency := int32(1500)
		obj.Spec.AudioFrequency = &audioFrequency
	}
	return nil
}

// +kubebuilder:webhook:path=/validate-radio-frelon-se-v1beta1-ft8beacon,mutating=false,failurePolicy=fail,sideEffects=None,groups=radio.frelon.se,resources=ft8beacons,verbs=create;update,versions=v1beta1,name=vft8beacon-v1beta1.kb.io,admissionReviewVersions=v1

// FT8BeaconCustomValidator validates the FT8Beacon resource.
type FT8BeaconCustomValidator struct{}

// ValidateCreate implements webhook.CustomValidator.
func (v *FT8BeaconCustomValidator) ValidateCreate(_ context.Context, obj *radiov1beta1.FT8Beacon) (admission.Warnings, error) {
	ft8beaconlog.Info("Validation for FT8Beacon upon creation", "name", obj.GetName())
	return nil, v.validate(obj)
}

// ValidateUpdate implements webhook.CustomValidator.
func (v *FT8BeaconCustomValidator) ValidateUpdate(_ context.Context, _, newObj *radiov1beta1.FT8Beacon) (admission.Warnings, error) {
	ft8beaconlog.Info("Validation for FT8Beacon upon update", "name", newObj.GetName())
	return nil, v.validate(newObj)
}

// ValidateDelete implements webhook.CustomValidator.
func (v *FT8BeaconCustomValidator) ValidateDelete(_ context.Context, obj *radiov1beta1.FT8Beacon) (admission.Warnings, error) {
	ft8beaconlog.Info("Validation for FT8Beacon upon deletion", "name", obj.GetName())
	return nil, nil
}

func (v *FT8BeaconCustomValidator) validate(beacon *radiov1beta1.FT8Beacon) error {
	specPath := field.NewPath("spec")
	var allErrs field.ErrorList

	if strings.TrimSpace(beacon.Spec.Callsign) == "" {
		allErrs = append(allErrs, field.Required(specPath.Child("callsign"), "must not be empty"))
	}
	if strings.TrimSpace(beacon.Spec.GridLocator) == "" {
		allErrs = append(allErrs, field.Required(specPath.Child("gridLocator"), "must not be empty"))
	} else if len(strings.TrimSpace(beacon.Spec.GridLocator)) != 4 {
		allErrs = append(allErrs, field.Invalid(specPath.Child("gridLocator"), beacon.Spec.GridLocator, "must be a four-character Maidenhead locator"))
	}

	frequency := beacon.Spec.Frequency.Value()
	if frequency < hackRFMinFrequency || frequency > hackRFMaxFrequency {
		allErrs = append(allErrs, field.Invalid(
			specPath.Child("frequency"),
			beacon.Spec.Frequency.String(),
			fmt.Sprintf("must be between %d Hz and %d Hz", hackRFMinFrequency, hackRFMaxFrequency),
		))
	}

	sampleRate := int64(2_000_000)
	if beacon.Spec.SampleRate != nil {
		sampleRate = beacon.Spec.SampleRate.Value()
	}
	if sampleRate < hackRFMinSampleRate || sampleRate > hackRFMaxSampleRate {
		allErrs = append(allErrs, field.Invalid(
			specPath.Child("sampleRate"),
			quantityString(beacon.Spec.SampleRate),
			fmt.Sprintf("must be between %d Hz and %d Hz", hackRFMinSampleRate, hackRFMaxSampleRate),
		))
	}

	txGain := int64(0)
	if beacon.Spec.TxGain != nil {
		txGain = beacon.Spec.TxGain.Value()
	}
	if txGain < 0 || txGain > hackRFMaxTxGain {
		allErrs = append(allErrs, field.Invalid(
			specPath.Child("txGain"),
			quantityString(beacon.Spec.TxGain),
			fmt.Sprintf("must be between 0 dB and %d dB", hackRFMaxTxGain),
		))
	}

	audioFrequency := int32(1500)
	if beacon.Spec.AudioFrequency != nil {
		audioFrequency = *beacon.Spec.AudioFrequency
	}
	if audioFrequency < 80 || audioFrequency > 4920 {
		allErrs = append(allErrs, field.Invalid(
			specPath.Child("audioFrequency"),
			audioFrequency,
			"must be between 80 and 4920 Hz",
		))
	}

	message := beacon.Spec.Message
	if message == "" {
		message = radiov1beta1.FT8BeaconMessageCQ
	}
	switch message {
	case radiov1beta1.FT8BeaconMessageCQ:
	case radiov1beta1.FT8BeaconMessageQSO:
		if strings.TrimSpace(beacon.Spec.RecipientCallsign) == "" {
			allErrs = append(allErrs, field.Required(specPath.Child("recipientCallsign"), "is required for QSO messages"))
		}
		if strings.TrimSpace(beacon.Spec.Report) == "" {
			allErrs = append(allErrs, field.Required(specPath.Child("report"), "is required for QSO messages"))
		}
	case radiov1beta1.FT8BeaconMessageRR73, radiov1beta1.FT8BeaconMessage73:
		if strings.TrimSpace(beacon.Spec.RecipientCallsign) == "" {
			allErrs = append(allErrs, field.Required(specPath.Child("recipientCallsign"), "is required for this message type"))
		}
	default:
		allErrs = append(allErrs, field.NotSupported(
			specPath.Child("message"), message, []string{"CQ", "QSO", "RR73", "73"},
		))
	}

	if len(allErrs) == 0 {
		return nil
	}
	return apierrors.NewInvalid(radiov1beta1.GroupVersion.WithKind("FT8Beacon").GroupKind(), beacon.Name, allErrs)
}
