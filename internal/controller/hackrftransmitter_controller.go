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
	"fmt"
	"path/filepath"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ref "k8s.io/client-go/tools/reference"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
)

const (
	hackRFTransmitterDefaultSampleRate = int64(10_000_000)
	hackRFTransmitterDefaultTxGain     = int64(0)
	hackRFTransmitterDefaultPort       = int32(1234)

	hackRFTransmitterSampleMountDir = "/samples"

	hackRFTransmitterPodPendingReason = "PodPending"
	hackRFTransmitterPodRunningReason = "PodRunning"
)

// HackRFTransmitterReconciler reconciles a HackRFTransmitter object.
type HackRFTransmitterReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	Image string
}

// +kubebuilder:rbac:groups=radio.frelon.se,resources=hackrftransmitters,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=radio.frelon.se,resources=hackrftransmitters/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=radio.frelon.se,resources=hackrftransmitters/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;update;patch;delete

// Reconcile creates and tracks a transmitting Pod for a HackRFTransmitter.
func (r *HackRFTransmitterReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("name", req.String())

	transmitter := &radiov1beta1.HackRFTransmitter{}
	if err := r.Get(ctx, req.NamespacedName, transmitter); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to get HackRFTransmitter: %w", err)
	}

	pod := &corev1.Pod{}
	if err := r.Get(ctx, req.NamespacedName, pod); err != nil {
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("failed to get transmitter Pod: %w", err)
		}

		pod, err = r.podForTransmitter(transmitter)
		if err != nil {
			return ctrl.Result{}, err
		}

		logger.Info("Creating transmitter Pod", "pod", pod.Name)
		if err := r.Create(ctx, pod); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to create transmitter Pod: %w", err)
		}
	}

	if !metav1.IsControlledBy(pod, transmitter) {
		return ctrl.Result{}, fmt.Errorf("transmitter Pod %q is not controlled by HackRFTransmitter", pod.Name)
	}

	if err := r.updateStatus(ctx, transmitter, pod); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, nil
}

func (r *HackRFTransmitterReconciler) podForTransmitter(transmitter *radiov1beta1.HackRFTransmitter) (*corev1.Pod, error) {
	if transmitter.Spec.Frequency.Sign() <= 0 {
		return nil, fmt.Errorf("frequency must be greater than zero")
	}

	sampleRate := hackRFTransmitterDefaultSampleRate
	if transmitter.Spec.SampleRate != nil {
		sampleRate = transmitter.Spec.SampleRate.Value()
	}
	if sampleRate <= 0 {
		return nil, fmt.Errorf("sample rate must be greater than zero")
	}

	txGain := hackRFTransmitterDefaultTxGain
	if transmitter.Spec.TxGain != nil {
		txGain = transmitter.Spec.TxGain.Value()
	}
	if txGain < 0 {
		return nil, fmt.Errorf("TX gain must not be negative")
	}

	image := r.Image
	if image == "" {
		image = HackRFDefaultImage
	}

	readOnlyRootFilesystem := true
	allowPrivilegeEscalation := false
	userID := int64(0)

	pod := &corev1.Pod{
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Name:    "transmitter",
					Image:   image,
					Command: []string{"/usr/local/bin/hackrf-transmitter"},
					Resources: corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							HackRFResourceName: *resource.NewQuantity(1, resource.DecimalSI),
						},
					},
					SecurityContext: &corev1.SecurityContext{
						// USB device nodes are root-owned. UID 0 can use the owner
						// read/write bits without any additional capabilities.
						RunAsUser:                &userID,
						ReadOnlyRootFilesystem:   &readOnlyRootFilesystem,
						AllowPrivilegeEscalation: &allowPrivilegeEscalation,
						Capabilities: &corev1.Capabilities{
							Drop: []corev1.Capability{"ALL"},
						},
					},
				},
			},
		},
	}

	var transmitterArgs []string
	commonArgs := []string{
		"--frequency", strconv.FormatInt(transmitter.Spec.Frequency.Value(), 10),
		"--sample-rate", strconv.FormatInt(sampleRate, 10),
		txGainFlag, strconv.FormatInt(txGain, 10),
	}

	switch {
	case transmitter.Spec.Source.Stream != nil:
		port := hackRFTransmitterDefaultPort
		if transmitter.Spec.Source.Stream.ContainerPort != nil {
			pod.Spec.Containers[0].Ports = append(pod.Spec.Containers[0].Ports, *transmitter.Spec.Source.Stream.ContainerPort)
			port = transmitter.Spec.Source.Stream.ContainerPort.ContainerPort
		}

		pod.Spec.Containers[0].Args = append(commonArgs, "--port", strconv.FormatInt(int64(port), 10))
	case transmitter.Spec.Source.File != nil:
		volume, mount, err := r.fileSourceVolumes(transmitter)
		if err != nil {
			return nil, err
		}

		transmitterArgs = append(commonArgs, "--file", filepath.Join(hackRFTransmitterSampleMountDir, fileSourcePath(transmitter)))
		if transmitter.Spec.Source.File.Repeat {
			transmitterArgs = append(transmitterArgs, "--repeat")
		}

		pod.Spec.Containers[0].Args = transmitterArgs
		pod.Spec.Volumes = append(pod.Spec.Volumes, *volume)
		pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts, *mount)
	default:
		return nil, fmt.Errorf("exactly one of Stream or File source must be set")
	}

	pod.Name = transmitter.Name
	pod.Namespace = transmitter.Namespace
	pod.Labels = map[string]string{
		"app.kubernetes.io/name":       hackRFTransmitterName,
		"app.kubernetes.io/instance":   transmitter.Name,
		"app.kubernetes.io/managed-by": "k8s-radio",
	}

	if err := controllerutil.SetControllerReference(transmitter, pod, r.Scheme); err != nil {
		return nil, fmt.Errorf("failed to set transmitter Pod owner reference: %w", err)
	}

	return pod, nil
}

// fileSourceVolumes mounts the IQ sample file of the File source read-only into
// the transmitter Pod.
func (r *HackRFTransmitterReconciler) fileSourceVolumes(transmitter *radiov1beta1.HackRFTransmitter) (*corev1.Volume, *corev1.VolumeMount, error) {
	file := transmitter.Spec.Source.File

	volume := corev1.Volume{Name: "samples"}
	mount := corev1.VolumeMount{
		Name:      volume.Name,
		MountPath: hackRFTransmitterSampleMountDir,
		ReadOnly:  true,
	}

	switch {
	case file.ConfigMap != nil:
		volume.VolumeSource = corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{
				Name: file.ConfigMap.Name,
			},
		}
	case file.PersistentVolumeClaim != nil:
		volume.VolumeSource = corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: file.PersistentVolumeClaim.ClaimName,
				ReadOnly:  true,
			},
		}
	default:
		return nil, nil, fmt.Errorf("exactly one of ConfigMap or PersistentVolumeClaim must be set")
	}

	return &volume, &mount, nil
}

// fileSourcePath returns the path of the IQ sample file relative to the sample
// mount directory.
func fileSourcePath(transmitter *radiov1beta1.HackRFTransmitter) string {
	file := transmitter.Spec.Source.File

	if file.ConfigMap != nil {
		return file.ConfigMap.Key
	}

	return file.PersistentVolumeClaim.Path
}

func (r *HackRFTransmitterReconciler) updateStatus(ctx context.Context, transmitter *radiov1beta1.HackRFTransmitter, pod *corev1.Pod) error {
	logger := log.FromContext(ctx)

	state := radiov1beta1.HackRFTransmitterStateWaiting
	condition := metav1.Condition{
		Type:               radiov1beta1.ReadyCondition,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: transmitter.Generation,
		Reason:             hackRFTransmitterPodPendingReason,
		Message:            "Waiting for transmitter Pod to run",
	}

	switch pod.Status.Phase {
	case corev1.PodRunning:
		state = radiov1beta1.HackRFTransmitterStateRunning
		condition.Status = metav1.ConditionTrue
		condition.Reason = hackRFTransmitterPodRunningReason
		condition.Message = "Transmitter Pod is running"
	case corev1.PodFailed:
		state = radiov1beta1.HackRFTransmitterStateFailed
		condition.Reason = radiov1beta1.PodFailedReason
		condition.Message = "Transmitter Pod failed"
	case corev1.PodSucceeded:
		state = radiov1beta1.HackRFTransmitterStateFailed
		condition.Reason = radiov1beta1.PodFailedReason
		condition.Message = "Transmitter Pod completed unexpectedly"
	}

	podRef, err := ref.GetReference(r.Scheme, pod)
	if err != nil {
		return fmt.Errorf("failed to create transmitter Pod reference: %w", err)
	}

	changed := transmitter.Status.State != state || !apiequality.Semantic.DeepEqual(transmitter.Status.Pod, podRef)
	conditionChanged := meta.SetStatusCondition(&transmitter.Status.Conditions, condition)
	if !changed && !conditionChanged {
		return nil
	}

	transmitter.Status.State = state
	transmitter.Status.Pod = podRef
	if err := r.Status().Update(ctx, transmitter); err != nil {
		return fmt.Errorf("failed to update HackRFTransmitter status: %w", err)
	}

	logger.Info("Updated HackRFTransmitter status", "state", state)
	return nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *HackRFTransmitterReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&radiov1beta1.HackRFTransmitter{}).
		Owns(&corev1.Pod{}).
		Named(hackRFTransmitterName).
		Complete(r)
}
