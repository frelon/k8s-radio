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
	"strconv"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
	ctrl "sigs.k8s.io/controller-runtime"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
)

const (
	sweepMinBinWidth = int64(2_445)     // hackrf_sweep lower bin width bound
	sweepMaxBinWidth = int64(2_800_000) // rtl_power upper bin width bound

	hackRFSweepMaxFrequency = int64(7_250_000_000) // hackrf_sweep frequency cap

	rtlSdrMinFrequency = int64(24_000_000)
	rtlSdrMaxFrequency = int64(1_766_000_000)

	hackRFMaxLnaGain = int64(40)
	hackRFMaxVgaGain = int64(62)

	rtlSdrMaxSweepGainDB = 49.6 // tuner gain limit in 0.1 dB steps

	sweepMinDetectionThreshold = -200.0
	sweepMaxDetectionThreshold = 100.0

	sweepMaxSignals = 1024
)

// nolint:unused
// log is for logging in this package.
var sweeplog = logf.Log.WithName("sweep-resource")

// SetupSweepWebhookWithManager registers the webhook for Sweep in the manager.
func SetupSweepWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr, &radiov1beta1.Sweep{}).
		WithValidator(&SweepCustomValidator{}).
		WithDefaulter(&SweepCustomDefaulter{}).
		Complete()
}

// +kubebuilder:webhook:path=/mutate-radio-frelon-se-v1beta1-sweep,mutating=true,failurePolicy=fail,sideEffects=None,groups=radio.frelon.se,resources=sweeps,verbs=create;update,versions=v1beta1,name=msweep-v1beta1.kb.io,admissionReviewVersions=v1

// SweepCustomDefaulter struct is responsible for setting default values on the custom resource of the
// Kind Sweep when those are created or updated.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as it is used only for temporary operations and does not need to be deeply copied.
type SweepCustomDefaulter struct{}

// Default implements webhook.CustomDefaulter so a webhook will be registered for the Kind Sweep.
func (d *SweepCustomDefaulter) Default(_ context.Context, obj *radiov1beta1.Sweep) error {
	sweeplog.Info("Defaulting for Sweep", "name", obj.GetName())

	if obj.Spec.BinWidth == nil {
		obj.Spec.BinWidth = resource.NewQuantity(100_000, resource.DecimalSI)
	}

	if obj.Spec.Detection == nil {
		obj.Spec.Detection = &radiov1beta1.Detection{}
	}

	if obj.Spec.Detection.Threshold == nil {
		threshold := -40.0
		obj.Spec.Detection.Threshold = &threshold
	}

	if obj.Spec.Detection.MaxSignals == nil {
		maxSignals := int32(16)
		obj.Spec.Detection.MaxSignals = &maxSignals
	}

	if obj.Spec.Device.HackRF != nil {
		if obj.Spec.Device.HackRF.LnaGain == nil {
			obj.Spec.Device.HackRF.LnaGain = resource.NewQuantity(32, resource.DecimalSI)
		}

		if obj.Spec.Device.HackRF.VgaGain == nil {
			obj.Spec.Device.HackRF.VgaGain = resource.NewQuantity(20, resource.DecimalSI)
		}
	}

	return nil
}

// NOTE: If you want to customise the 'path', use the flags '--defaulting-path' or '--validation-path'.
// +kubebuilder:webhook:path=/validate-radio-frelon-se-v1beta1-sweep,mutating=false,failurePolicy=fail,sideEffects=None,groups=radio.frelon.se,resources=sweeps,verbs=create;update,versions=v1beta1,name=vsweep-v1beta1.kb.io,admissionReviewVersions=v1

// SweepCustomValidator struct is responsible for validating the Sweep resource
// when it is created, updated, or deleted.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as this struct is used only for temporary operations and does not need to be deeply copied.
type SweepCustomValidator struct{}

// ValidateCreate implements webhook.CustomValidator so a webhook will be registered for the type Sweep.
func (v *SweepCustomValidator) ValidateCreate(_ context.Context, obj *radiov1beta1.Sweep) (admission.Warnings, error) {
	sweeplog.Info("Validation for Sweep upon creation", "name", obj.GetName())

	return nil, v.validate(obj)
}

// ValidateUpdate implements webhook.CustomValidator so a webhook will be registered for the type Sweep.
func (v *SweepCustomValidator) ValidateUpdate(_ context.Context, _, newObj *radiov1beta1.Sweep) (admission.Warnings, error) {
	sweeplog.Info("Validation for Sweep upon update", "name", newObj.GetName())

	return nil, v.validate(newObj)
}

// ValidateDelete implements webhook.CustomValidator so a webhook will be registered for the type Sweep.
func (v *SweepCustomValidator) ValidateDelete(_ context.Context, obj *radiov1beta1.Sweep) (admission.Warnings, error) {
	sweeplog.Info("Validation for Sweep upon deletion", "name", obj.GetName())

	return nil, nil
}

func (v *SweepCustomValidator) validate(sweep *radiov1beta1.Sweep) error {
	specPath := field.NewPath("spec")

	allErrs := make(field.ErrorList, 0, 7)

	allErrs = append(allErrs, validateSweepDevice(sweep, specPath.Child("device"))...)
	allErrs = append(allErrs, validateFrequencyRange(sweep.Spec.Range, specPath.Child("range"))...)
	allErrs = append(allErrs, validateBinWidth(sweep.Spec.BinWidth, specPath.Child("binWidth"))...)
	allErrs = append(allErrs, validateDuration(sweep.Spec.Duration, specPath.Child("duration"))...)
	allErrs = append(allErrs, validateDetection(sweep.Spec.Detection, specPath.Child("detection"))...)

	if len(allErrs) == 0 {
		return nil
	}

	return apierrors.NewInvalid(radiov1beta1.GroupVersion.WithKind("Sweep").GroupKind(), sweep.Name, allErrs)
}

func validateSweepDevice(sweep *radiov1beta1.Sweep, devicePath *field.Path) field.ErrorList {
	var errs field.ErrorList

	device := sweep.Spec.Device

	if (device.HackRF == nil) == (device.RtlSdr == nil) {
		errs = append(errs, field.Required(devicePath, "exactly one of hackrf or rtlSdr must be set"))
		return errs
	}

	if device.HackRF != nil {
		errs = append(errs, validateHackRFSweepDevice(sweep, devicePath.Child("hackrf"))...)
	} else {
		errs = append(errs, validateRtlSdrSweepDevice(sweep, devicePath.Child("rtlSdr"))...)
	}

	return errs
}

func validateHackRFSweepDevice(sweep *radiov1beta1.Sweep, devicePath *field.Path) field.ErrorList {
	var errs field.ErrorList

	device := sweep.Spec.Device.HackRF

	if device.LnaGain != nil {
		if lnaGain := device.LnaGain.Value(); lnaGain < 0 || lnaGain > hackRFMaxLnaGain || lnaGain%8 != 0 {
			errs = append(errs, field.Invalid(
				devicePath.Child("lnaGain"),
				device.LnaGain.String(),
				fmt.Sprintf("must be between 0 dB and %d dB in 8 dB steps", hackRFMaxLnaGain),
			))
		}
	}

	if device.VgaGain != nil {
		if vgaGain := device.VgaGain.Value(); vgaGain < 0 || vgaGain > hackRFMaxVgaGain || vgaGain%2 != 0 {
			errs = append(errs, field.Invalid(
				devicePath.Child("vgaGain"),
				device.VgaGain.String(),
				fmt.Sprintf("must be between 0 dB and %d dB in 2 dB steps", hackRFMaxVgaGain),
			))
		}
	}

	if stop := sweep.Spec.Range.Stop.Value(); stop > hackRFSweepMaxFrequency {
		errs = append(errs, field.Invalid(
			devicePath.Child("range", "stop"),
			sweep.Spec.Range.Stop.String(),
			fmt.Sprintf("must not be higher than %d Hz", hackRFSweepMaxFrequency),
		))
	}

	return errs
}

func validateRtlSdrSweepDevice(sweep *radiov1beta1.Sweep, devicePath *field.Path) field.ErrorList {
	var errs field.ErrorList

	device := sweep.Spec.Device.RtlSdr

	if device.Gain != nil {
		gain := device.Gain.AsApproximateFloat64()

		switch {
		case gain < 0:
			errs = append(errs, field.Invalid(
				devicePath.Child("gain"),
				device.Gain.String(),
				"must not be negative",
			))
		case gain > rtlSdrMaxSweepGainDB:
			errs = append(errs, field.Invalid(
				devicePath.Child("gain"),
				device.Gain.String(),
				fmt.Sprintf("must not be higher than %s dB", strconv.FormatFloat(rtlSdrMaxSweepGainDB, 'f', 1, 64)),
			))
		}
	}

	if start := sweep.Spec.Range.Start.Value(); start < rtlSdrMinFrequency {
		errs = append(errs, field.Invalid(
			devicePath.Child("range", "start"),
			sweep.Spec.Range.Start.String(),
			fmt.Sprintf("must not be lower than %d Hz", rtlSdrMinFrequency),
		))
	}

	if stop := sweep.Spec.Range.Stop.Value(); stop > rtlSdrMaxFrequency {
		errs = append(errs, field.Invalid(
			devicePath.Child("range", "stop"),
			sweep.Spec.Range.Stop.String(),
			fmt.Sprintf("must not be higher than %d Hz", rtlSdrMaxFrequency),
		))
	}

	return errs
}

func validateFrequencyRange(rng radiov1beta1.FrequencyRange, rangePath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if start := rng.Start.Value(); start <= 0 {
		errs = append(errs, field.Invalid(
			rangePath.Child("start"),
			rng.Start.String(),
			"must be greater than zero",
		))
	} else if start >= rng.Stop.Value() {
		errs = append(errs, field.Invalid(
			rangePath.Child("start"),
			rng.Start.String(),
			"must be less than range stop",
		))
	}

	return errs
}

func validateBinWidth(binWidth *resource.Quantity, binWidthPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if binWidth == nil {
		return errs
	}

	if value := binWidth.Value(); value < sweepMinBinWidth || value > sweepMaxBinWidth {
		errs = append(errs, field.Invalid(
			binWidthPath,
			binWidth.String(),
			fmt.Sprintf("must be between %d Hz and %d Hz", sweepMinBinWidth, sweepMaxBinWidth),
		))
	}

	return errs
}

func validateDuration(duration *metav1.Duration, durationPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if duration != nil && duration.Duration <= 0 {
		errs = append(errs, field.Invalid(
			durationPath,
			duration.Duration.String(),
			"must be greater than zero",
		))
	}

	return errs
}

func validateDetection(detection *radiov1beta1.Detection, detectionPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if detection == nil {
		return errs
	}

	if detection.Threshold != nil {
		if threshold := *detection.Threshold; threshold < sweepMinDetectionThreshold || threshold > sweepMaxDetectionThreshold {
			errs = append(errs, field.Invalid(
				detectionPath.Child("threshold"),
				threshold,
				fmt.Sprintf("must be between %g dB and %g dB", sweepMinDetectionThreshold, sweepMaxDetectionThreshold),
			))
		}
	}

	if detection.MaxSignals != nil {
		if maxSignals := *detection.MaxSignals; maxSignals < 1 || maxSignals > sweepMaxSignals {
			errs = append(errs, field.Invalid(
				detectionPath.Child("maxSignals"),
				maxSignals,
				fmt.Sprintf("must be between 1 and %d", sweepMaxSignals),
			))
		}
	}

	return errs
}
