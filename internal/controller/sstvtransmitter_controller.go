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
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"slices"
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
	sstvTransmitterDefaultImage           = "sstvtransmitter:dev"
	sstvTransmitterDefaultSampleRate      = int64(2_000_000)
	sstvTransmitterDefaultTxGain          = int64(0)
	sstvTransmitterStreamPort             = int32(1234)
	sstvTransmitterModulatorSuffix        = "-modulator"
	sstvTransmitterConfigAnnotation       = "sstvtransmitter.frelon.se/config-hash"
	sstvTransmitterImageMountDir          = "/images"
	sstvTransmitterRequeueAfter           = 5 * time.Second
	sstvTransmitterRecreateAfter          = time.Second
	sstvTransmitterResourcesPendingReason = "ResourcesPending"
	sstvTransmitterRunningReason          = "TransmitterRunning"
)

// SSTVTransmitterReconciler reconciles a SSTVTransmitter object.
type SSTVTransmitterReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	// Image is the image used by the SSTV modulator Pod.
	Image string
}

// +kubebuilder:rbac:groups=radio.frelon.se,resources=sstvtransmitters,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=radio.frelon.se,resources=sstvtransmitters/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=radio.frelon.se,resources=sstvtransmitters/finalizers,verbs=update
// +kubebuilder:rbac:groups=radio.frelon.se,resources=hackrftransmitters,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=radio.frelon.se,resources=hackrftransmitters/status,verbs=get
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update;patch;delete

type sstvTransmitterConfig struct {
	sampleRate int64
	txGain     int64
	mode       radiov1beta1.SSTVMode
	image      radiov1beta1.SSTVImageSource
	imagePath  string
}

// Reconcile creates the child transmitter, its stream Service, and the Pod
// that modulates the configured image and continuously streams I/Q samples.
func (r *SSTVTransmitterReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	transmitterCR := &radiov1beta1.SSTVTransmitter{}
	if err := r.Get(ctx, req.NamespacedName, transmitterCR); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to get SSTVTransmitter: %w", err)
	}

	config, err := configForSSTVTransmitter(transmitterCR.Spec)
	if err != nil {
		return ctrl.Result{}, err
	}

	transmitter, err := r.ensureTransmitter(ctx, transmitterCR, config)
	if err != nil {
		return ctrl.Result{}, err
	}
	service, err := r.ensureStreamService(ctx, transmitterCR)
	if err != nil {
		return ctrl.Result{}, err
	}

	// Stop the modulator before replacing a radio Pod whose immutable arguments
	// no longer match the desired transmitter configuration.
	stalePod, stale, err := r.staleTransmitterPod(ctx, transmitter, config)
	if err != nil {
		return ctrl.Result{}, err
	}
	if stale {
		if err := r.deleteModulator(ctx, transmitterCR); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.Delete(ctx, stalePod); err != nil && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("failed to delete stale transmitter Pod: %w", err)
		}
		log.FromContext(ctx).Info("Recreating transmitter Pod", "pod", stalePod.Name)
		return ctrl.Result{RequeueAfter: sstvTransmitterRecreateAfter}, nil
	}

	modulator, recreate, err := r.ensureModulator(ctx, transmitterCR, service, config)
	if err != nil {
		return ctrl.Result{}, err
	}
	if recreate {
		return ctrl.Result{RequeueAfter: sstvTransmitterRecreateAfter}, nil
	}

	if err := r.updateStatus(ctx, transmitterCR, transmitter, modulator); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: sstvTransmitterRequeueAfter}, nil
}

func configForSSTVTransmitter(spec radiov1beta1.SSTVTransmitterSpec) (sstvTransmitterConfig, error) {
	if spec.Frequency.Sign() <= 0 {
		return sstvTransmitterConfig{}, fmt.Errorf("frequency must be greater than zero")
	}

	sampleRate := sstvTransmitterDefaultSampleRate
	if spec.SampleRate != nil {
		sampleRate = spec.SampleRate.Value()
	}
	if sampleRate < 2_000_000 || sampleRate > 20_000_000 {
		return sstvTransmitterConfig{}, fmt.Errorf("sampleRate must be between 2000000 and 20000000 Hz")
	}

	txGain := sstvTransmitterDefaultTxGain
	if spec.TxGain != nil {
		txGain = spec.TxGain.Value()
	}
	if txGain < 0 || txGain > 47 {
		return sstvTransmitterConfig{}, fmt.Errorf("txGain must be between 0 and 47 dB")
	}

	mode := spec.Mode
	if mode == "" {
		mode = radiov1beta1.SSTVModeMartinM1
	}
	if mode != radiov1beta1.SSTVModeMartinM1 {
		return sstvTransmitterConfig{}, fmt.Errorf("unsupported SSTV mode %q", mode)
	}

	imagePath, err := sstvImagePath(spec.Image)
	if err != nil {
		return sstvTransmitterConfig{}, err
	}
	return sstvTransmitterConfig{
		sampleRate: sampleRate,
		txGain:     txGain,
		mode:       mode,
		image:      spec.Image,
		imagePath:  imagePath,
	}, nil
}

func sstvImagePath(source radiov1beta1.SSTVImageSource) (string, error) {
	if (source.ConfigMap == nil) == (source.PersistentVolumeClaim == nil) {
		return "", fmt.Errorf("exactly one of ConfigMap or PersistentVolumeClaim must be set")
	}
	if source.ConfigMap != nil {
		if source.ConfigMap.Name == "" || source.ConfigMap.Key == "" {
			return "", fmt.Errorf("ConfigMap name and key must not be empty")
		}
		return source.ConfigMap.Key, nil
	}

	claim := source.PersistentVolumeClaim
	if claim.ClaimName == "" {
		return "", fmt.Errorf("PersistentVolumeClaim claimName must not be empty")
	}
	if claim.Path == "" || path.IsAbs(claim.Path) || slices.Contains(strings.Split(path.Clean(claim.Path), "/"), "..") {
		return "", fmt.Errorf("image path must be a safe relative path")
	}
	return claim.Path, nil
}

func (r *SSTVTransmitterReconciler) ensureTransmitter(ctx context.Context, transmitterCR *radiov1beta1.SSTVTransmitter, config sstvTransmitterConfig) (*radiov1beta1.HackRFTransmitter, error) {
	transmitter := &radiov1beta1.HackRFTransmitter{
		Name: transmitterCR.Name, Namespace: transmitterCR.Namespace,
	}
	desiredSpec := sstvHackRFTransmitterSpec(transmitterCR, config)

	// Do not let the child controller observe a radio configuration change
	// before the current modulator has been stopped.
	existing := &radiov1beta1.HackRFTransmitter{}
	err := r.Get(ctx, client.ObjectKeyFromObject(transmitter), existing)
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("failed to get existing HackRFTransmitter: %w", err)
	}
	if err == nil && existing.UID != "" && metav1.IsControlledBy(existing, transmitterCR) &&
		!apiequality.Semantic.DeepEqual(existing.Spec, desiredSpec) {
		if err := r.deleteModulator(ctx, transmitterCR); err != nil {
			return nil, err
		}
	}

	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, transmitter, func() error {
		if transmitter.UID != "" && !metav1.IsControlledBy(transmitter, transmitterCR) {
			return fmt.Errorf("HackRFTransmitter %q is controlled by another object", transmitter.Name)
		}
		transmitter.Labels = beaconLabels(transmitterCR.Name, hackRFTransmitterName)
		transmitter.Spec = desiredSpec
		return controllerutil.SetControllerReference(transmitterCR, transmitter, r.Scheme)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to reconcile HackRFTransmitter: %w", err)
	}
	return transmitter, nil
}

func sstvHackRFTransmitterSpec(transmitterCR *radiov1beta1.SSTVTransmitter, config sstvTransmitterConfig) radiov1beta1.HackRFTransmitterSpec {
	return radiov1beta1.HackRFTransmitterSpec{
		Frequency:  transmitterCR.Spec.Frequency,
		SampleRate: resource.NewQuantity(config.sampleRate, resource.DecimalSI),
		TxGain:     resource.NewQuantity(config.txGain, resource.DecimalSI),
		Source: radiov1beta1.HackRFTransmitterSource{
			Stream: &radiov1beta1.StreamSource{
				ContainerPort: &corev1.ContainerPort{
					ContainerPort: sstvTransmitterStreamPort,
					Protocol:      corev1.ProtocolTCP,
				},
			},
		},
	}
}

func (r *SSTVTransmitterReconciler) ensureStreamService(ctx context.Context, transmitterCR *radiov1beta1.SSTVTransmitter) (*corev1.Service, error) {
	service := &corev1.Service{Name: transmitterCR.Name, Namespace: transmitterCR.Namespace}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, service, func() error {
		if service.UID != "" && !metav1.IsControlledBy(service, transmitterCR) {
			return fmt.Errorf("service %q is controlled by another object", service.Name)
		}
		service.Labels = beaconLabels(transmitterCR.Name, "sstvtransmitter-stream")
		service.Spec.Selector = map[string]string{
			nameLabelKey:     hackRFTransmitterName,
			instanceLabelKey: transmitterCR.Name,
		}
		service.Spec.Ports = []corev1.ServicePort{{
			Name:       "iq",
			Port:       sstvTransmitterStreamPort,
			TargetPort: intstr.FromInt32(sstvTransmitterStreamPort),
			Protocol:   corev1.ProtocolTCP,
		}}
		return controllerutil.SetControllerReference(transmitterCR, service, r.Scheme)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to reconcile stream Service: %w", err)
	}
	return service, nil
}

// staleTransmitterPod returns the existing Pod when its immutable arguments or
// terminal phase require replacement. It does not delete the Pod itself.
func (r *SSTVTransmitterReconciler) staleTransmitterPod(ctx context.Context, transmitter *radiov1beta1.HackRFTransmitter, config sstvTransmitterConfig) (*corev1.Pod, bool, error) {
	pod := &corev1.Pod{}
	key := client.ObjectKey{Name: transmitter.Name, Namespace: transmitter.Namespace}
	if err := r.Get(ctx, key, pod); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("failed to get transmitter Pod: %w", err)
	}
	if !metav1.IsControlledBy(pod, transmitter) {
		return nil, false, fmt.Errorf("transmitter Pod %q is controlled by another object", pod.Name)
	}

	desiredArgs := []string{
		radioFrequencyFlag, strconv.FormatInt(transmitter.Spec.Frequency.Value(), 10),
		radioSampleRateFlag, strconv.FormatInt(config.sampleRate, 10),
		txGainFlag, strconv.FormatInt(config.txGain, 10),
		radioPortFlag, strconv.FormatInt(int64(sstvTransmitterStreamPort), 10),
	}
	stale := pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded ||
		len(pod.Spec.Containers) != 1 || !apiequality.Semantic.DeepEqual(pod.Spec.Containers[0].Args, desiredArgs)
	return pod, stale, nil
}

func (r *SSTVTransmitterReconciler) deleteModulator(ctx context.Context, transmitterCR *radiov1beta1.SSTVTransmitter) error {
	modulator := &corev1.Pod{}
	key := client.ObjectKey{Name: transmitterCR.Name + sstvTransmitterModulatorSuffix, Namespace: transmitterCR.Namespace}
	if err := r.Get(ctx, key, modulator); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("failed to get modulator Pod: %w", err)
	}
	if !metav1.IsControlledBy(modulator, transmitterCR) {
		return fmt.Errorf("modulator Pod %q is controlled by another object", modulator.Name)
	}
	if err := r.Delete(ctx, modulator); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("failed to delete modulator Pod: %w", err)
	}
	return nil
}

func (r *SSTVTransmitterReconciler) ensureModulator(ctx context.Context, transmitterCR *radiov1beta1.SSTVTransmitter, service *corev1.Service, config sstvTransmitterConfig) (*corev1.Pod, bool, error) {
	desired, err := r.modulatorPod(transmitterCR, service, config)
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

	if !metav1.IsControlledBy(existing, transmitterCR) {
		return nil, false, fmt.Errorf("modulator Pod %q is controlled by another object", existing.Name)
	}
	if existing.Annotations[sstvTransmitterConfigAnnotation] != desired.Annotations[sstvTransmitterConfigAnnotation] {
		log.FromContext(ctx).Info("Recreating modulator Pod after configuration change", "pod", existing.Name)
		if err := r.Delete(ctx, existing); err != nil && !apierrors.IsNotFound(err) {
			return nil, false, fmt.Errorf("failed to delete outdated modulator Pod: %w", err)
		}
		return nil, true, nil
	}
	if existing.Status.Phase == corev1.PodSucceeded || existing.Status.Phase == corev1.PodFailed {
		if err := r.Delete(ctx, existing); err != nil && !apierrors.IsNotFound(err) {
			return nil, false, fmt.Errorf("failed to delete completed modulator Pod: %w", err)
		}
		return nil, true, nil
	}
	return existing, false, nil
}

func (r *SSTVTransmitterReconciler) modulatorPod(transmitterCR *radiov1beta1.SSTVTransmitter, service *corev1.Service, config sstvTransmitterConfig) (*corev1.Pod, error) {
	image := r.Image
	if image == "" {
		image = sstvTransmitterDefaultImage
	}
	configHash, err := sstvModulatorConfigHash(config, image)
	if err != nil {
		return nil, err
	}

	volume, mount, err := sstvImageVolume(config.image)
	if err != nil {
		return nil, err
	}
	automountServiceAccountToken := false
	terminationGracePeriod := int64(10)
	pod := &corev1.Pod{
		Name:      transmitterCR.Name + sstvTransmitterModulatorSuffix,
		Namespace: transmitterCR.Namespace,
		Labels:    beaconLabels(transmitterCR.Name, "sstvtransmitter-modulator"),
		Annotations: map[string]string{
			sstvTransmitterConfigAnnotation: configHash,
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyOnFailure,
			AutomountServiceAccountToken:  &automountServiceAccountToken,
			TerminationGracePeriodSeconds: &terminationGracePeriod,
			Volumes:                       []corev1.Volume{volume},
			Containers: []corev1.Container{{
				Name:    modulatorContainerName,
				Image:   image,
				Command: []string{"/usr/local/bin/sstv-transmitter"},
				Args: []string{
					"--mode", string(config.mode),
					radioSampleRateFlag, strconv.FormatInt(config.sampleRate, 10),
					"--image", filepath.Join(sstvTransmitterImageMountDir, config.imagePath),
					modulatorHostFlag, service.Name + "." + service.Namespace + ".svc",
					radioPortFlag, strconv.FormatInt(int64(sstvTransmitterStreamPort), 10),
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
				SecurityContext: nonRootContainerSecurityContext(),
				VolumeMounts:    []corev1.VolumeMount{mount},
			}},
		},
	}
	if err := controllerutil.SetControllerReference(transmitterCR, pod, r.Scheme); err != nil {
		return nil, fmt.Errorf("failed to set modulator owner reference: %w", err)
	}
	return pod, nil
}

func sstvImageVolume(source radiov1beta1.SSTVImageSource) (corev1.Volume, corev1.VolumeMount, error) {
	volume := corev1.Volume{Name: "image"}
	mount := corev1.VolumeMount{Name: volume.Name, MountPath: sstvTransmitterImageMountDir, ReadOnly: true}
	switch {
	case source.ConfigMap != nil:
		volume.VolumeSource = corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{Name: source.ConfigMap.Name}}
	case source.PersistentVolumeClaim != nil:
		volume.VolumeSource = corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
			ClaimName: source.PersistentVolumeClaim.ClaimName,
			ReadOnly:  true,
		}}
	default:
		return corev1.Volume{}, corev1.VolumeMount{}, fmt.Errorf("exactly one image source must be set")
	}
	return volume, mount, nil
}

func sstvModulatorConfigHash(config sstvTransmitterConfig, image string) (string, error) {
	payload := struct {
		Mode       radiov1beta1.SSTVMode        `json:"mode"`
		SampleRate int64                        `json:"sampleRate"`
		TxGain     int64                        `json:"txGain"`
		Image      radiov1beta1.SSTVImageSource `json:"image"`
		Modulator  string                       `json:"modulator"`
	}{
		Mode: config.mode, SampleRate: config.sampleRate, TxGain: config.txGain,
		Image: config.image, Modulator: image,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal SSTV modulator configuration: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (r *SSTVTransmitterReconciler) updateStatus(ctx context.Context, transmitterCR *radiov1beta1.SSTVTransmitter, transmitter *radiov1beta1.HackRFTransmitter, modulator *corev1.Pod) error {
	state := radiov1beta1.SSTVTransmitterStateWaiting
	condition := metav1.Condition{
		Type:               radiov1beta1.ReadyCondition,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: transmitterCR.Generation,
		Reason:             sstvTransmitterResourcesPendingReason,
		Message:            beaconResourcesPendingMessage,
	}
	switch {
	case transmitter.Status.State == radiov1beta1.HackRFTransmitterStateFailed || modulator.Status.Phase == corev1.PodFailed:
		state = radiov1beta1.SSTVTransmitterStateFailed
		condition.Reason = radiov1beta1.PodFailedReason
		condition.Message = "SSTV transmitter or modulator failed"
	case modulator.Status.Phase == corev1.PodSucceeded:
		state = radiov1beta1.SSTVTransmitterStateFailed
		condition.Reason = radiov1beta1.PodFailedReason
		condition.Message = beaconModulatorCompletedMessage
	case transmitter.Status.State == radiov1beta1.HackRFTransmitterStateRunning && modulator.Status.Phase == corev1.PodRunning:
		state = radiov1beta1.SSTVTransmitterStateRunning
		condition.Status = metav1.ConditionTrue
		condition.Reason = sstvTransmitterRunningReason
		condition.Message = "SSTV transmitter is transmitting"
	}

	transmitterRef, err := ref.GetReference(r.Scheme, transmitter)
	if err != nil {
		return fmt.Errorf("failed to create transmitter reference: %w", err)
	}
	modulatorRef, err := ref.GetReference(r.Scheme, modulator)
	if err != nil {
		return fmt.Errorf("failed to create modulator reference: %w", err)
	}
	changed := transmitterCR.Status.State != state ||
		!apiequality.Semantic.DeepEqual(transmitterCR.Status.Transmitter, transmitterRef) ||
		!apiequality.Semantic.DeepEqual(transmitterCR.Status.Modulator, modulatorRef)
	conditionChanged := meta.SetStatusCondition(&transmitterCR.Status.Conditions, condition)
	if !changed && !conditionChanged {
		return nil
	}
	transmitterCR.Status.State = state
	transmitterCR.Status.Transmitter = transmitterRef
	transmitterCR.Status.Modulator = modulatorRef
	if err := r.Status().Update(ctx, transmitterCR); err != nil {
		return fmt.Errorf("failed to update SSTVTransmitter status: %w", err)
	}
	return nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *SSTVTransmitterReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&radiov1beta1.SSTVTransmitter{}).
		Owns(&radiov1beta1.HackRFTransmitter{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.Pod{}).
		Named("sstvtransmitter").
		Complete(r)
}
