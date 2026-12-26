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
	"github.com/frelon/k8s-radio/internal/cw"
)

// nolint:unused
// log is for logging in this package.
var cwbeaconlog = logf.Log.WithName("cwbeacon-resource")

// SetupCWBeaconWebhookWithManager registers the webhook for CWBeacon in the manager.
func SetupCWBeaconWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr, &radiov1beta1.CWBeacon{}).
		WithValidator(&CWBeaconCustomValidator{}).
		WithDefaulter(&CWBeaconCustomDefaulter{}).
		Complete()
}

// +kubebuilder:webhook:path=/mutate-radio-frelon-se-v1beta1-cwbeacon,mutating=true,failurePolicy=fail,sideEffects=None,groups=radio.frelon.se,resources=cwbeacons,verbs=create;update,versions=v1beta1,name=mcwbeacon-v1beta1.kb.io,admissionReviewVersions=v1

// CWBeaconCustomDefaulter sets defaults for the CWBeacon API.
type CWBeaconCustomDefaulter struct{}

// Default implements webhook.CustomDefaulter.
func (d *CWBeaconCustomDefaulter) Default(_ context.Context, obj *radiov1beta1.CWBeacon) error {
	cwbeaconlog.Info("Defaulting for CWBeacon", "name", obj.GetName())

	if obj.Spec.SampleRate == nil {
		obj.Spec.SampleRate = resource.NewQuantity(2_000_000, resource.DecimalSI)
	}
	if obj.Spec.TxGain == nil {
		obj.Spec.TxGain = resource.NewQuantity(0, resource.DecimalSI)
	}
	if obj.Spec.AudioFrequency == nil {
		audioFrequency := int32(cw.DefaultAudioFrequency)
		obj.Spec.AudioFrequency = &audioFrequency
	}
	if obj.Spec.WordsPerMinute == nil {
		wordsPerMinute := int32(cw.DefaultWordsPerMinute)
		obj.Spec.WordsPerMinute = &wordsPerMinute
	}
	return nil
}

// +kubebuilder:webhook:path=/validate-radio-frelon-se-v1beta1-cwbeacon,mutating=false,failurePolicy=fail,sideEffects=None,groups=radio.frelon.se,resources=cwbeacons,verbs=create;update,versions=v1beta1,name=vcwbeacon-v1beta1.kb.io,admissionReviewVersions=v1

// CWBeaconCustomValidator validates the CWBeacon resource.
type CWBeaconCustomValidator struct{}

// ValidateCreate implements webhook.CustomValidator.
func (v *CWBeaconCustomValidator) ValidateCreate(_ context.Context, obj *radiov1beta1.CWBeacon) (admission.Warnings, error) {
	cwbeaconlog.Info("Validation for CWBeacon upon creation", "name", obj.GetName())
	return nil, v.validate(obj)
}

// ValidateUpdate implements webhook.CustomValidator.
func (v *CWBeaconCustomValidator) ValidateUpdate(_ context.Context, _, newObj *radiov1beta1.CWBeacon) (admission.Warnings, error) {
	cwbeaconlog.Info("Validation for CWBeacon upon update", "name", newObj.GetName())
	return nil, v.validate(newObj)
}

// ValidateDelete implements webhook.CustomValidator.
func (v *CWBeaconCustomValidator) ValidateDelete(_ context.Context, obj *radiov1beta1.CWBeacon) (admission.Warnings, error) {
	cwbeaconlog.Info("Validation for CWBeacon upon deletion", "name", obj.GetName())
	return nil, nil
}

func (v *CWBeaconCustomValidator) validate(beacon *radiov1beta1.CWBeacon) error {
	specPath := field.NewPath("spec")
	var allErrs field.ErrorList

	if strings.TrimSpace(beacon.Spec.Message) == "" {
		allErrs = append(allErrs, field.Required(specPath.Child("message"), "must not be empty"))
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

	audioFrequency := int32(cw.DefaultAudioFrequency)
	if beacon.Spec.AudioFrequency != nil {
		audioFrequency = *beacon.Spec.AudioFrequency
	}
	if !cw.ValidAudioFrequency(sampleRate, int64(audioFrequency)) {
		allErrs = append(allErrs, field.Invalid(
			specPath.Child("audioFrequency"),
			audioFrequency,
			"must be non-negative and below half the sample rate",
		))
	}

	wordsPerMinute := int32(cw.DefaultWordsPerMinute)
	if beacon.Spec.WordsPerMinute != nil {
		wordsPerMinute = *beacon.Spec.WordsPerMinute
	}
	if wordsPerMinute < 1 || wordsPerMinute > 100 {
		allErrs = append(allErrs, field.Invalid(
			specPath.Child("wordsPerMinute"), wordsPerMinute, "must be between 1 and 100",
		))
	}

	if strings.TrimSpace(beacon.Spec.Message) != "" && wordsPerMinute > 0 {
		if _, err := cw.Encode(beacon.Spec.Message, int(wordsPerMinute)); err != nil {
			allErrs = append(allErrs, field.Invalid(specPath.Child("message"), beacon.Spec.Message, err.Error()))
		}
	}

	if len(allErrs) == 0 {
		return nil
	}
	return apierrors.NewInvalid(radiov1beta1.GroupVersion.WithKind("CWBeacon").GroupKind(), beacon.Name, allErrs)
}
