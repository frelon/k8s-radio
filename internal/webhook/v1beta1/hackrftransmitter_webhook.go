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
	"path"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation/field"
	ctrl "sigs.k8s.io/controller-runtime"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
)

const (
	hackRFMinFrequency = int64(1_000_000)
	hackRFMaxFrequency = int64(6_000_000_000)

	hackRFMinSampleRate = int64(2_000_000)
	hackRFMaxSampleRate = int64(20_000_000)

	hackRFMaxTxGain = int64(47)

	hackRFMaxPort = int32(65535)
)

// nolint:unused
// log is for logging in this package.
var hackrftransmitterlog = logf.Log.WithName("hackrftransmitter-resource")

// SetupHackRFTransmitterWebhookWithManager registers the webhook for HackRFTransmitter in the manager.
func SetupHackRFTransmitterWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr, &radiov1beta1.HackRFTransmitter{}).
		WithValidator(&HackRFTransmitterCustomValidator{}).
		WithDefaulter(&HackRFTransmitterCustomDefaulter{}).
		Complete()
}

// +kubebuilder:webhook:path=/mutate-radio-frelon-se-v1beta1-hackrftransmitter,mutating=true,failurePolicy=fail,sideEffects=None,groups=radio.frelon.se,resources=hackrftransmitters,verbs=create;update,versions=v1beta1,name=mhackrftransmitter-v1beta1.kb.io,admissionReviewVersions=v1

// HackRFTransmitterCustomDefaulter struct is responsible for setting default values on the custom resource of the
// Kind HackRFTransmitter when those are created or updated.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as it is used only for temporary operations and does not need to be deeply copied.
type HackRFTransmitterCustomDefaulter struct{}

// Default implements webhook.CustomDefaulter so a webhook will be registered for the Kind HackRFTransmitter.
func (d *HackRFTransmitterCustomDefaulter) Default(_ context.Context, obj *radiov1beta1.HackRFTransmitter) error {
	hackrftransmitterlog.Info("Defaulting for HackRFTransmitter", "name", obj.GetName())

	if obj.Spec.SampleRate == nil {
		obj.Spec.SampleRate = resource.NewQuantity(10_000_000, resource.DecimalSI)
	}

	if obj.Spec.TxGain == nil {
		obj.Spec.TxGain = resource.NewQuantity(0, resource.DecimalSI)
	}

	return nil
}

// NOTE: If you want to customise the 'path', use the flags '--defaulting-path' or '--validation-path'.
// +kubebuilder:webhook:path=/validate-radio-frelon-se-v1beta1-hackrftransmitter,mutating=false,failurePolicy=fail,sideEffects=None,groups=radio.frelon.se,resources=hackrftransmitters,verbs=create;update,versions=v1beta1,name=vhackrftransmitter-v1beta1.kb.io,admissionReviewVersions=v1

// HackRFTransmitterCustomValidator struct is responsible for validating the HackRFTransmitter resource
// when it is created, updated, or deleted.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as this struct is used only for temporary operations and does not need to be deeply copied.
type HackRFTransmitterCustomValidator struct{}

// ValidateCreate implements webhook.CustomValidator so a webhook will be registered for the type HackRFTransmitter.
func (v *HackRFTransmitterCustomValidator) ValidateCreate(_ context.Context, obj *radiov1beta1.HackRFTransmitter) (admission.Warnings, error) {
	hackrftransmitterlog.Info("Validation for HackRFTransmitter upon creation", "name", obj.GetName())

	return nil, v.validate(obj)
}

// ValidateUpdate implements webhook.CustomValidator so a webhook will be registered for the type HackRFTransmitter.
func (v *HackRFTransmitterCustomValidator) ValidateUpdate(_ context.Context, _, newObj *radiov1beta1.HackRFTransmitter) (admission.Warnings, error) {
	hackrftransmitterlog.Info("Validation for HackRFTransmitter upon update", "name", newObj.GetName())

	return nil, v.validate(newObj)
}

// ValidateDelete implements webhook.CustomValidator so a webhook will be registered for the type HackRFTransmitter.
func (v *HackRFTransmitterCustomValidator) ValidateDelete(_ context.Context, obj *radiov1beta1.HackRFTransmitter) (admission.Warnings, error) {
	hackrftransmitterlog.Info("Validation for HackRFTransmitter upon deletion", "name", obj.GetName())

	return nil, nil
}

func (v *HackRFTransmitterCustomValidator) validate(transmitter *radiov1beta1.HackRFTransmitter) error {
	specPath := field.NewPath("spec")

	var allErrs field.ErrorList

	if frequency := transmitter.Spec.Frequency.Value(); frequency < hackRFMinFrequency || frequency > hackRFMaxFrequency {
		allErrs = append(allErrs, field.Invalid(
			specPath.Child("frequency"),
			transmitter.Spec.Frequency.String(),
			fmt.Sprintf("must be between %d Hz and %d Hz", hackRFMinFrequency, hackRFMaxFrequency),
		))
	}

	if sampleRate := quantityOrDefault(transmitter.Spec.SampleRate); sampleRate < hackRFMinSampleRate || sampleRate > hackRFMaxSampleRate {
		allErrs = append(allErrs, field.Invalid(
			specPath.Child("sampleRate"),
			quantityString(transmitter.Spec.SampleRate),
			fmt.Sprintf("must be between %d Hz and %d Hz", hackRFMinSampleRate, hackRFMaxSampleRate),
		))
	}

	if txGain := quantityOrDefault(transmitter.Spec.TxGain); txGain < 0 || txGain > hackRFMaxTxGain {
		allErrs = append(allErrs, field.Invalid(
			specPath.Child("txGain"),
			quantityString(transmitter.Spec.TxGain),
			fmt.Sprintf("must be between 0 dB and %d dB", hackRFMaxTxGain),
		))
	}

	allErrs = append(allErrs, validateSource(transmitter, specPath.Child("source"))...)

	if len(allErrs) == 0 {
		return nil
	}

	return apierrors.NewInvalid(radiov1beta1.GroupVersion.WithKind("HackRFTransmitter").GroupKind(), transmitter.Name, allErrs)
}

func validateSource(transmitter *radiov1beta1.HackRFTransmitter, sourcePath *field.Path) field.ErrorList {
	var errs field.ErrorList

	source := transmitter.Spec.Source

	if (source.Stream == nil) == (source.File == nil) {
		errs = append(errs, field.Required(sourcePath, "exactly one of stream or file must be set"))
		return errs
	}

	if source.Stream != nil {
		errs = append(errs, validateStreamSource(source.Stream, sourcePath.Child("stream"))...)
		return errs
	}

	if (source.File.ConfigMap == nil) == (source.File.PersistentVolumeClaim == nil) {
		errs = append(errs, field.Required(sourcePath.Child("file"), "exactly one of configMap or persistentVolumeClaim must be set"))
		return errs
	}

	if source.File.ConfigMap != nil {
		if source.File.ConfigMap.Name == "" {
			errs = append(errs, field.Required(sourcePath.Child("file", "configMap", "name"), "must not be empty"))
		}
		if source.File.ConfigMap.Key == "" {
			errs = append(errs, field.Required(sourcePath.Child("file", "configMap", "key"), "must not be empty"))
		}
		return errs
	}

	pvcPath := sourcePath.Child("file", "persistentVolumeClaim")

	if source.File.PersistentVolumeClaim.ClaimName == "" {
		errs = append(errs, field.Required(pvcPath.Child("claimName"), "must not be empty"))
	}

	errs = append(errs, validateSampleFilePath(source.File.PersistentVolumeClaim.Path, pvcPath.Child("path"))...)

	return errs
}

func validateStreamSource(stream *radiov1beta1.StreamSource, streamPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if stream.ContainerPort != nil && (stream.ContainerPort.ContainerPort < 1 || stream.ContainerPort.ContainerPort > hackRFMaxPort) {
		errs = append(errs, field.Invalid(
			streamPath.Child("port", "containerPort"),
			stream.ContainerPort.ContainerPort,
			fmt.Sprintf("must be between 1 and %d", hackRFMaxPort),
		))
	}

	return errs
}

func validateSampleFilePath(samplePath string, samplePathField *field.Path) field.ErrorList {
	if samplePath == "" {
		errs := field.ErrorList{field.Required(samplePathField, "must not be empty")}
		return errs
	}

	var errs field.ErrorList

	if path.IsAbs(samplePath) {
		errs = append(errs, field.Invalid(samplePathField, samplePath, "must be a path relative to the volume root"))
	}

	if slices.Contains(strings.Split(path.Clean(samplePath), "/"), "..") {
		errs = append(errs, field.Invalid(samplePathField, samplePath, "must not traverse outside the volume"))
	}

	return errs
}

func quantityOrDefault(quantity *resource.Quantity) int64 {
	if quantity == nil {
		return 0
	}

	return quantity.Value()
}

func quantityString(quantity *resource.Quantity) string {
	if quantity == nil {
		return ""
	}

	return quantity.String()
}
