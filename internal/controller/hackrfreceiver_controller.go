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
	HackRFResourceName = "frelon.se/hackrf"
	HackRFDefaultImage = "hackrf:dev"

	hackRFDefaultSampleRate = int64(10_000_000)
	hackRFDefaultPort       = int32(1234)

	hackRFPodPendingReason = "PodPending"
	hackRFPodRunningReason = "PodRunning"
)

// HackRFReceiverReconciler reconciles a HackRFReceiver object.
type HackRFReceiverReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	Image string
}

// +kubebuilder:rbac:groups=radio.frelon.se,resources=hackrfreceivers,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=radio.frelon.se,resources=hackrfreceivers/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=radio.frelon.se,resources=hackrfreceivers/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;update;patch;delete

// Reconcile creates and tracks a streaming Pod for a HackRFReceiver.
func (r *HackRFReceiverReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("name", req.String())

	receiver := &radiov1beta1.HackRFReceiver{}
	if err := r.Get(ctx, req.NamespacedName, receiver); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to get HackRFReceiver: %w", err)
	}

	pod := &corev1.Pod{}
	if err := r.Get(ctx, req.NamespacedName, pod); err != nil {
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("failed to get receiver Pod: %w", err)
		}

		pod, err = r.podForReceiver(receiver)
		if err != nil {
			return ctrl.Result{}, err
		}

		logger.Info("Creating receiver Pod", "pod", pod.Name)
		if err := r.Create(ctx, pod); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to create receiver Pod: %w", err)
		}
	}

	if !metav1.IsControlledBy(pod, receiver) {
		return ctrl.Result{}, fmt.Errorf("receiver Pod %q is not controlled by HackRFReceiver", pod.Name)
	}

	if err := r.updateStatus(ctx, receiver, pod); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, nil
}

func (r *HackRFReceiverReconciler) podForReceiver(receiver *radiov1beta1.HackRFReceiver) (*corev1.Pod, error) {
	if receiver.Spec.Frequency.Sign() <= 0 {
		return nil, fmt.Errorf("frequency must be greater than zero")
	}

	sampleRate := hackRFDefaultSampleRate
	if receiver.Spec.SampleRate != nil {
		sampleRate = receiver.Spec.SampleRate.Value()
	}
	if sampleRate <= 0 {
		return nil, fmt.Errorf("sample rate must be greater than zero")
	}

	listenPort := hackRFDefaultPort
	var ports []corev1.ContainerPort
	if receiver.Spec.ContainerPort != nil {
		ports = append(ports, *receiver.Spec.ContainerPort)
		listenPort = receiver.Spec.ContainerPort.ContainerPort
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
					Name:    "receiver",
					Image:   image,
					Command: []string{"/usr/local/bin/hackrf-receiver"},
					Args: []string{
						"--frequency", strconv.FormatInt(receiver.Spec.Frequency.Value(), 10),
						"--sample-rate", strconv.FormatInt(sampleRate, 10),
						"--port", strconv.FormatInt(int64(listenPort), 10),
					},
					Ports: ports,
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
	pod.Name = receiver.Name
	pod.Namespace = receiver.Namespace
	pod.Labels = map[string]string{
		"app.kubernetes.io/name":       "hackrfreceiver",
		"app.kubernetes.io/instance":   receiver.Name,
		"app.kubernetes.io/managed-by": "k8s-radio",
	}

	if err := controllerutil.SetControllerReference(receiver, pod, r.Scheme); err != nil {
		return nil, fmt.Errorf("failed to set receiver Pod owner reference: %w", err)
	}

	return pod, nil
}

func (r *HackRFReceiverReconciler) updateStatus(ctx context.Context, receiver *radiov1beta1.HackRFReceiver, pod *corev1.Pod) error {
	logger := log.FromContext(ctx)

	state := radiov1beta1.HackRFStateWaiting
	condition := metav1.Condition{
		Type:               radiov1beta1.ReadyCondition,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: receiver.Generation,
		Reason:             hackRFPodPendingReason,
		Message:            "Waiting for receiver Pod to run",
	}

	switch pod.Status.Phase {
	case corev1.PodRunning:
		state = radiov1beta1.HackRFStateRunning
		condition.Status = metav1.ConditionTrue
		condition.Reason = hackRFPodRunningReason
		condition.Message = "Receiver Pod is running"
	case corev1.PodFailed:
		state = radiov1beta1.HackRFStateFailed
		condition.Reason = radiov1beta1.PodFailedReason
		condition.Message = "Receiver Pod failed"
	case corev1.PodSucceeded:
		state = radiov1beta1.HackRFStateFailed
		condition.Reason = radiov1beta1.PodFailedReason
		condition.Message = "Receiver Pod completed unexpectedly"
	}

	podRef, err := ref.GetReference(r.Scheme, pod)
	if err != nil {
		return fmt.Errorf("failed to create receiver Pod reference: %w", err)
	}

	changed := receiver.Status.State != state || !apiequality.Semantic.DeepEqual(receiver.Status.Pod, podRef)
	conditionChanged := meta.SetStatusCondition(&receiver.Status.Conditions, condition)
	if !changed && !conditionChanged {
		return nil
	}

	receiver.Status.State = state
	receiver.Status.Pod = podRef
	if err := r.Status().Update(ctx, receiver); err != nil {
		return fmt.Errorf("failed to update HackRFReceiver status: %w", err)
	}

	logger.Info("Updated HackRFReceiver status", "state", state)
	return nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *HackRFReceiverReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&radiov1beta1.HackRFReceiver{}).
		Owns(&corev1.Pod{}).
		Named("hackrfreceiver").
		Complete(r)
}
