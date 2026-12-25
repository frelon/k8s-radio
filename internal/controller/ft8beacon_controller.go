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
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	ref "k8s.io/client-go/tools/reference"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
)

const (
	ft8BeaconDefaultImage          = "ft8beacon:dev"
	ft8BeaconDefaultSampleRate     = int64(2_000_000)
	ft8BeaconDefaultTxGain         = int64(0)
	ft8BeaconDefaultAudioFrequency = int32(1500)
	ft8BeaconStreamPort            = int32(1234)
	ft8BeaconModulatorSuffix       = "-modulator"
	ft8BeaconConfigAnnotation      = "ft8beacon.frelon.se/config-hash"
	ft8BeaconRequeueAfter          = 5 * time.Second
	ft8BeaconRecreateAfter         = time.Second
	ft8FrequencyFlag               = "--frequency"
	ft8SampleRateFlag              = "--sample-rate"
	ft8PortFlag                    = "--port"

	ft8BeaconResourcesPendingReason = "ResourcesPending"
	ft8BeaconRunningReason          = "BeaconRunning"
)

// FT8BeaconReconciler reconciles a FT8Beacon object.
type FT8BeaconReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	// Image is the image used by the FT8 modulator Pod.
	Image string
}

// +kubebuilder:rbac:groups=radio.frelon.se,resources=ft8beacons,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=radio.frelon.se,resources=ft8beacons/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=radio.frelon.se,resources=ft8beacons/finalizers,verbs=update
// +kubebuilder:rbac:groups=radio.frelon.se,resources=hackrftransmitters,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=radio.frelon.se,resources=hackrftransmitters/status,verbs=get
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update;patch;delete

type ft8BeaconConfig struct {
	message        string
	sampleRate     int64
	txGain         int64
	audioFrequency int32
}

// Reconcile creates the child transmitter, its stream Service, and the Pod
// that modulates the configured message and streams IQ samples to it.
func (r *FT8BeaconReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	beacon := &radiov1beta1.FT8Beacon{}
	if err := r.Get(ctx, req.NamespacedName, beacon); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to get FT8Beacon: %w", err)
	}

	config, err := configForFT8Beacon(beacon.Spec)
	if err != nil {
		return ctrl.Result{}, err
	}

	transmitter, err := r.ensureTransmitter(ctx, beacon, config)
	if err != nil {
		return ctrl.Result{}, err
	}
	recreateTransmitter, err := r.ensureTransmitterPod(ctx, transmitter, config)
	if err != nil {
		return ctrl.Result{}, err
	}
	if recreateTransmitter {
		return ctrl.Result{RequeueAfter: ft8BeaconRecreateAfter}, nil
	}

	service, err := r.ensureStreamService(ctx, beacon)
	if err != nil {
		return ctrl.Result{}, err
	}

	modulator, recreate, err := r.ensureModulator(ctx, beacon, service, config)
	if err != nil {
		return ctrl.Result{}, err
	}
	if recreate {
		return ctrl.Result{RequeueAfter: ft8BeaconRecreateAfter}, nil
	}

	if err := r.updateStatus(ctx, beacon, transmitter, modulator); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: ft8BeaconRequeueAfter}, nil
}

func configForFT8Beacon(spec radiov1beta1.FT8BeaconSpec) (ft8BeaconConfig, error) {
	if spec.Frequency.Sign() <= 0 {
		return ft8BeaconConfig{}, fmt.Errorf("frequency must be greater than zero")
	}
	if strings.TrimSpace(spec.Callsign) == "" {
		return ft8BeaconConfig{}, fmt.Errorf("callsign must not be empty")
	}
	if len(strings.TrimSpace(spec.GridLocator)) != 4 {
		return ft8BeaconConfig{}, fmt.Errorf("gridLocator must be a four-character Maidenhead locator")
	}

	sampleRate := ft8BeaconDefaultSampleRate
	if spec.SampleRate != nil {
		sampleRate = spec.SampleRate.Value()
	}
	if sampleRate < 2_000_000 || sampleRate > 20_000_000 {
		return ft8BeaconConfig{}, fmt.Errorf("sampleRate must be between 2000000 and 20000000 Hz")
	}

	txGain := ft8BeaconDefaultTxGain
	if spec.TxGain != nil {
		txGain = spec.TxGain.Value()
	}
	if txGain < 0 || txGain > 47 {
		return ft8BeaconConfig{}, fmt.Errorf("txGain must be between 0 and 47 dB")
	}

	audioFrequency := ft8BeaconDefaultAudioFrequency
	if spec.AudioFrequency != nil {
		audioFrequency = *spec.AudioFrequency
	}
	if audioFrequency < 80 || audioFrequency > 4920 {
		return ft8BeaconConfig{}, fmt.Errorf("audioFrequency must be between 80 and 4920 Hz")
	}

	messageType := spec.Message
	if messageType == "" {
		messageType = radiov1beta1.FT8BeaconMessageCQ
	}

	callsign := strings.ToUpper(strings.TrimSpace(spec.Callsign))
	gridLocator := strings.ToUpper(strings.TrimSpace(spec.GridLocator))
	recipient := strings.ToUpper(strings.TrimSpace(spec.RecipientCallsign))
	report := strings.ToUpper(strings.TrimSpace(spec.Report))

	var message string
	switch messageType {
	case radiov1beta1.FT8BeaconMessageCQ:
		message = fmt.Sprintf("CQ %s %s", callsign, gridLocator)
	case radiov1beta1.FT8BeaconMessageQSO:
		if recipient == "" || report == "" {
			return ft8BeaconConfig{}, fmt.Errorf("recipientCallsign and report are required for QSO messages")
		}
		message = fmt.Sprintf("%s %s %s", callsign, recipient, report)
	case radiov1beta1.FT8BeaconMessageRR73:
		if recipient == "" {
			return ft8BeaconConfig{}, fmt.Errorf("recipientCallsign is required for RR73 messages")
		}
		message = fmt.Sprintf("%s %s RR73", recipient, callsign)
	case radiov1beta1.FT8BeaconMessage73:
		if recipient == "" {
			return ft8BeaconConfig{}, fmt.Errorf("recipientCallsign is required for 73 messages")
		}
		message = fmt.Sprintf("%s %s 73", recipient, callsign)
	default:
		return ft8BeaconConfig{}, fmt.Errorf("unsupported FT8 message type %q", messageType)
	}

	return ft8BeaconConfig{
		message:        message,
		sampleRate:     sampleRate,
		txGain:         txGain,
		audioFrequency: audioFrequency,
	}, nil
}

func (r *FT8BeaconReconciler) ensureTransmitter(ctx context.Context, beacon *radiov1beta1.FT8Beacon, config ft8BeaconConfig) (*radiov1beta1.HackRFTransmitter, error) {
	transmitter := &radiov1beta1.HackRFTransmitter{
		Name: beacon.Name, Namespace: beacon.Namespace,
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, transmitter, func() error {
		if transmitter.UID != "" && !metav1.IsControlledBy(transmitter, beacon) {
			return fmt.Errorf("HackRFTransmitter %q is controlled by another object", transmitter.Name)
		}
		transmitter.Labels = beaconLabels(beacon.Name, "hackrftransmitter")
		transmitter.Spec = radiov1beta1.HackRFTransmitterSpec{
			Frequency:  beacon.Spec.Frequency,
			SampleRate: resource.NewQuantity(config.sampleRate, resource.DecimalSI),
			TxGain:     resource.NewQuantity(config.txGain, resource.DecimalSI),
			Source: radiov1beta1.HackRFTransmitterSource{
				Stream: &radiov1beta1.StreamSource{
					ContainerPort: &corev1.ContainerPort{
						ContainerPort: ft8BeaconStreamPort,
						Protocol:      corev1.ProtocolTCP,
					},
				},
			},
		}
		return controllerutil.SetControllerReference(beacon, transmitter, r.Scheme)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to reconcile HackRFTransmitter: %w", err)
	}
	return transmitter, nil
}

// ensureTransmitterPod replaces a transmitter Pod when its immutable command
// no longer matches the child spec. The HackRFTransmitter controller recreates
// the Pod on its next reconciliation.
func (r *FT8BeaconReconciler) ensureTransmitterPod(ctx context.Context, transmitter *radiov1beta1.HackRFTransmitter, config ft8BeaconConfig) (bool, error) {
	pod := &corev1.Pod{}
	key := client.ObjectKey{Name: transmitter.Name, Namespace: transmitter.Namespace}
	if err := r.Get(ctx, key, pod); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("failed to get transmitter Pod: %w", err)
	}
	if !metav1.IsControlledBy(pod, transmitter) {
		return false, fmt.Errorf("transmitter Pod %q is controlled by another object", pod.Name)
	}

	desiredArgs := []string{
		ft8FrequencyFlag, strconv.FormatInt(transmitter.Spec.Frequency.Value(), 10),
		ft8SampleRateFlag, strconv.FormatInt(config.sampleRate, 10),
		"--tx-gain", strconv.FormatInt(config.txGain, 10),
		ft8PortFlag, strconv.FormatInt(int64(ft8BeaconStreamPort), 10),
	}
	stale := pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded ||
		len(pod.Spec.Containers) != 1 ||
		!apiequality.Semantic.DeepEqual(pod.Spec.Containers[0].Args, desiredArgs)
	if !stale {
		return false, nil
	}

	log.FromContext(ctx).Info("Recreating transmitter Pod", "pod", pod.Name)
	if err := r.Delete(ctx, pod); err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("failed to delete stale transmitter Pod: %w", err)
	}
	return true, nil
}

func (r *FT8BeaconReconciler) ensureStreamService(ctx context.Context, beacon *radiov1beta1.FT8Beacon) (*corev1.Service, error) {
	service := &corev1.Service{
		Name: beacon.Name, Namespace: beacon.Namespace,
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, service, func() error {
		if service.UID != "" && !metav1.IsControlledBy(service, beacon) {
			return fmt.Errorf("service %q is controlled by another object", service.Name)
		}
		service.Labels = beaconLabels(beacon.Name, "ft8beacon-stream")
		service.Spec.Selector = map[string]string{
			nameLabelKey:     "hackrftransmitter",
			instanceLabelKey: beacon.Name,
		}
		service.Spec.Ports = []corev1.ServicePort{
			{
				Name:       "iq",
				Port:       ft8BeaconStreamPort,
				TargetPort: intstr.FromInt32(ft8BeaconStreamPort),
				Protocol:   corev1.ProtocolTCP,
			},
		}
		return controllerutil.SetControllerReference(beacon, service, r.Scheme)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to reconcile stream Service: %w", err)
	}
	return service, nil
}

func (r *FT8BeaconReconciler) ensureModulator(ctx context.Context, beacon *radiov1beta1.FT8Beacon, service *corev1.Service, config ft8BeaconConfig) (*corev1.Pod, bool, error) {
	desired, err := r.modulatorPod(beacon, service, config)
	if err != nil {
		return nil, false, fmt.Errorf("failed to build modulator Pod: %w", err)
	}
	existing := &corev1.Pod{}
	key := client.ObjectKeyFromObject(desired)
	if err := r.Get(ctx, key, existing); err != nil {
		if !apierrors.IsNotFound(err) {
			return nil, false, fmt.Errorf("failed to get modulator Pod: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil {
			return nil, false, fmt.Errorf("failed to create modulator Pod: %w", err)
		}
		return desired, false, nil
	}

	if !metav1.IsControlledBy(existing, beacon) {
		return nil, false, fmt.Errorf("modulator Pod %q is controlled by another object", existing.Name)
	}
	if existing.Annotations[ft8BeaconConfigAnnotation] != desired.Annotations[ft8BeaconConfigAnnotation] {
		log.FromContext(ctx).Info("Recreating modulator Pod after configuration change", "pod", existing.Name)
		if err := r.Delete(ctx, existing); err != nil && !apierrors.IsNotFound(err) {
			return nil, false, fmt.Errorf("failed to delete outdated modulator Pod: %w", err)
		}
		return nil, true, nil
	}
	if existing.Status.Phase == corev1.PodSucceeded {
		if err := r.Delete(ctx, existing); err != nil && !apierrors.IsNotFound(err) {
			return nil, false, fmt.Errorf("failed to delete completed modulator Pod: %w", err)
		}
		return nil, true, nil
	}
	return existing, false, nil
}

func (r *FT8BeaconReconciler) modulatorPod(beacon *radiov1beta1.FT8Beacon, service *corev1.Service, config ft8BeaconConfig) (*corev1.Pod, error) {
	image := r.Image
	if image == "" {
		image = ft8BeaconDefaultImage
	}

	runAsNonRoot := true
	readOnlyRootFilesystem := true
	allowPrivilegeEscalation := false
	automountServiceAccountToken := false
	terminationGracePeriod := int64(10)

	pod := &corev1.Pod{
		Name:      beacon.Name + ft8BeaconModulatorSuffix,
		Namespace: beacon.Namespace,
		Labels:    beaconLabels(beacon.Name, "ft8beacon-modulator"),
		Annotations: map[string]string{
			ft8BeaconConfigAnnotation: modulatorConfigHash(config, image),
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyOnFailure,
			AutomountServiceAccountToken:  &automountServiceAccountToken,
			TerminationGracePeriodSeconds: &terminationGracePeriod,
			Containers: []corev1.Container{
				{
					Name:    "modulator",
					Image:   image,
					Command: []string{"/usr/local/bin/ft8-beacon"},
					Args: []string{
						"--message", config.message,
						ft8SampleRateFlag, strconv.FormatInt(config.sampleRate, 10),
						"--audio-frequency", strconv.FormatInt(int64(config.audioFrequency), 10),
						"--host", service.Name + "." + service.Namespace + ".svc",
						ft8PortFlag, strconv.FormatInt(int64(ft8BeaconStreamPort), 10),
					},
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("250m"),
							corev1.ResourceMemory: resource.MustParse("128Mi"),
						},
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("2"),
							corev1.ResourceMemory: resource.MustParse("512Mi"),
						},
					},
					SecurityContext: &corev1.SecurityContext{
						RunAsNonRoot:             &runAsNonRoot,
						ReadOnlyRootFilesystem:   &readOnlyRootFilesystem,
						AllowPrivilegeEscalation: &allowPrivilegeEscalation,
						Capabilities: &corev1.Capabilities{
							Drop: []corev1.Capability{dropAllCapability},
						},
					},
				},
			},
		},
	}

	if err := controllerutil.SetControllerReference(beacon, pod, r.Scheme); err != nil {
		return nil, fmt.Errorf("failed to set modulator owner reference: %w", err)
	}
	return pod, nil
}

func modulatorConfigHash(config ft8BeaconConfig, image string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d\x00%s", config.message, config.sampleRate, config.audioFrequency, image)))
	return fmt.Sprintf("%x", sum)
}

func beaconLabels(instance, name string) map[string]string {
	return map[string]string{
		nameLabelKey:     name,
		instanceLabelKey: instance,
		managedByLabel:   managedByValue,
	}
}

func (r *FT8BeaconReconciler) updateStatus(ctx context.Context, beacon *radiov1beta1.FT8Beacon, transmitter *radiov1beta1.HackRFTransmitter, modulator *corev1.Pod) error {
	state := radiov1beta1.FT8BeaconStateWaiting
	condition := metav1.Condition{
		Type:               radiov1beta1.ReadyCondition,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: beacon.Generation,
		Reason:             ft8BeaconResourcesPendingReason,
		Message:            "Waiting for transmitter and modulator Pods to run",
	}

	switch {
	case transmitter.Status.State == radiov1beta1.HackRFTransmitterStateFailed || modulator.Status.Phase == corev1.PodFailed:
		state = radiov1beta1.FT8BeaconStateFailed
		condition.Reason = radiov1beta1.PodFailedReason
		condition.Message = "FT8 beacon transmitter or modulator failed"
	case modulator.Status.Phase == corev1.PodSucceeded:
		state = radiov1beta1.FT8BeaconStateFailed
		condition.Reason = radiov1beta1.PodFailedReason
		condition.Message = "Modulator Pod completed unexpectedly"
	case transmitter.Status.State == radiov1beta1.HackRFTransmitterStateRunning && modulator.Status.Phase == corev1.PodRunning:
		state = radiov1beta1.FT8BeaconStateRunning
		condition.Status = metav1.ConditionTrue
		condition.Reason = ft8BeaconRunningReason
		condition.Message = "FT8 beacon is transmitting"
	}

	transmitterRef, err := ref.GetReference(r.Scheme, transmitter)
	if err != nil {
		return fmt.Errorf("failed to create transmitter reference: %w", err)
	}
	modulatorRef, err := ref.GetReference(r.Scheme, modulator)
	if err != nil {
		return fmt.Errorf("failed to create modulator reference: %w", err)
	}

	changed := beacon.Status.State != state ||
		!apiequality.Semantic.DeepEqual(beacon.Status.Transmitter, transmitterRef) ||
		!apiequality.Semantic.DeepEqual(beacon.Status.Modulator, modulatorRef)
	conditionChanged := meta.SetStatusCondition(&beacon.Status.Conditions, condition)
	if !changed && !conditionChanged {
		return nil
	}

	beacon.Status.State = state
	beacon.Status.Transmitter = transmitterRef
	beacon.Status.Modulator = modulatorRef
	if err := r.Status().Update(ctx, beacon); err != nil {
		return fmt.Errorf("failed to update FT8Beacon status: %w", err)
	}
	return nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *FT8BeaconReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&radiov1beta1.FT8Beacon{}).
		Owns(&radiov1beta1.HackRFTransmitter{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.Pod{}).
		Named("ft8beacon").
		Complete(r)
}
