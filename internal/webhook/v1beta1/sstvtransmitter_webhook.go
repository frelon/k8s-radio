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
var sstvtransmitterlog = logf.Log.WithName("sstvtransmitter-resource")

// SetupSSTVTransmitterWebhookWithManager registers the webhook for SSTVTransmitter in the manager.
func SetupSSTVTransmitterWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr, &radiov1beta1.SSTVTransmitter{}).
		WithValidator(&SSTVTransmitterCustomValidator{}).
		WithDefaulter(&SSTVTransmitterCustomDefaulter{}).
		Complete()
}

// +kubebuilder:webhook:path=/mutate-radio-frelon-se-v1beta1-sstvtransmitter,mutating=true,failurePolicy=fail,sideEffects=None,groups=radio.frelon.se,resources=sstvtransmitters,verbs=create;update,versions=v1beta1,name=msstvtransmitter-v1beta1.kb.io,admissionReviewVersions=v1

// SSTVTransmitterCustomDefaulter sets defaults for the SSTVTransmitter API.
type SSTVTransmitterCustomDefaulter struct{}

// Default implements webhook.CustomDefaulter.
func (d *SSTVTransmitterCustomDefaulter) Default(_ context.Context, obj *radiov1beta1.SSTVTransmitter) error {
	sstvtransmitterlog.Info("Defaulting for SSTVTransmitter", "name", obj.GetName())

	if obj.Spec.SampleRate == nil {
		obj.Spec.SampleRate = resource.NewQuantity(2_000_000, resource.DecimalSI)
	}
	if obj.Spec.TxGain == nil {
		obj.Spec.TxGain = resource.NewQuantity(0, resource.DecimalSI)
	}
	if obj.Spec.Mode == "" {
		obj.Spec.Mode = radiov1beta1.SSTVModeMartinM1
	}

	return nil
}

// +kubebuilder:webhook:path=/validate-radio-frelon-se-v1beta1-sstvtransmitter,mutating=false,failurePolicy=fail,sideEffects=None,groups=radio.frelon.se,resources=sstvtransmitters,verbs=create;update,versions=v1beta1,name=vsstvtransmitter-v1beta1.kb.io,admissionReviewVersions=v1

// SSTVTransmitterCustomValidator validates the SSTVTransmitter resource.
type SSTVTransmitterCustomValidator struct{}

// ValidateCreate implements webhook.CustomValidator.
func (v *SSTVTransmitterCustomValidator) ValidateCreate(_ context.Context, obj *radiov1beta1.SSTVTransmitter) (admission.Warnings, error) {
	sstvtransmitterlog.Info("Validation for SSTVTransmitter upon creation", "name", obj.GetName())
	return nil, v.validate(obj)
}

// ValidateUpdate implements webhook.CustomValidator.
func (v *SSTVTransmitterCustomValidator) ValidateUpdate(_ context.Context, _, newObj *radiov1beta1.SSTVTransmitter) (admission.Warnings, error) {
	sstvtransmitterlog.Info("Validation for SSTVTransmitter upon update", "name", newObj.GetName())
	return nil, v.validate(newObj)
}

// ValidateDelete implements webhook.CustomValidator.
func (v *SSTVTransmitterCustomValidator) ValidateDelete(_ context.Context, _ *radiov1beta1.SSTVTransmitter) (admission.Warnings, error) {
	return nil, nil
}

func (v *SSTVTransmitterCustomValidator) validate(transmitter *radiov1beta1.SSTVTransmitter) error {
	specPath := field.NewPath("spec")
	var allErrs field.ErrorList

	frequency := transmitter.Spec.Frequency.Value()
	if frequency < hackRFMinFrequency || frequency > hackRFMaxFrequency {
		allErrs = append(allErrs, field.Invalid(
			specPath.Child("frequency"),
			transmitter.Spec.Frequency.String(),
			fmt.Sprintf("must be between %d Hz and %d Hz", hackRFMinFrequency, hackRFMaxFrequency),
		))
	}

	sampleRate := int64(2_000_000)
	if transmitter.Spec.SampleRate != nil {
		sampleRate = transmitter.Spec.SampleRate.Value()
	}
	if sampleRate < hackRFMinSampleRate || sampleRate > hackRFMaxSampleRate {
		allErrs = append(allErrs, field.Invalid(
			specPath.Child("sampleRate"),
			quantityString(transmitter.Spec.SampleRate),
			fmt.Sprintf("must be between %d Hz and %d Hz", hackRFMinSampleRate, hackRFMaxSampleRate),
		))
	}

	txGain := int64(0)
	if transmitter.Spec.TxGain != nil {
		txGain = transmitter.Spec.TxGain.Value()
	}
	if txGain < 0 || txGain > hackRFMaxTxGain {
		allErrs = append(allErrs, field.Invalid(
			specPath.Child("txGain"),
			quantityString(transmitter.Spec.TxGain),
			fmt.Sprintf("must be between 0 dB and %d dB", hackRFMaxTxGain),
		))
	}

	mode := transmitter.Spec.Mode
	if mode == "" {
		mode = radiov1beta1.SSTVModeMartinM1
	}
	if mode != radiov1beta1.SSTVModeMartinM1 {
		allErrs = append(allErrs, field.NotSupported(
			specPath.Child("mode"), mode, []string{string(radiov1beta1.SSTVModeMartinM1)},
		))
	}

	allErrs = append(allErrs, validateSSTVImageSource(transmitter.Spec.Image, specPath.Child("image"))...)

	if len(allErrs) == 0 {
		return nil
	}
	return apierrors.NewInvalid(radiov1beta1.GroupVersion.WithKind("SSTVTransmitter").GroupKind(), transmitter.Name, allErrs)
}

func validateSSTVImageSource(source radiov1beta1.SSTVImageSource, sourcePath *field.Path) field.ErrorList {
	if (source.ConfigMap == nil) == (source.PersistentVolumeClaim == nil) {
		return field.ErrorList{field.Required(sourcePath, "exactly one of configMap or persistentVolumeClaim must be set")}
	}

	if source.ConfigMap != nil {
		var errs field.ErrorList
		if source.ConfigMap.Name == "" {
			errs = append(errs, field.Required(sourcePath.Child("configMap", "name"), "must not be empty"))
		}
		if source.ConfigMap.Key == "" {
			errs = append(errs, field.Required(sourcePath.Child("configMap", "key"), "must not be empty"))
		}
		return errs
	}

	pvcPath := sourcePath.Child("persistentVolumeClaim")
	var errs field.ErrorList
	if source.PersistentVolumeClaim.ClaimName == "" {
		errs = append(errs, field.Required(pvcPath.Child("claimName"), "must not be empty"))
	}
	errs = append(errs, validateSampleFilePath(source.PersistentVolumeClaim.Path, pvcPath.Child("path"))...)
	return errs
}
