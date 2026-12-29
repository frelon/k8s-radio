/*
Copyright 2026.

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
	"time"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ref "k8s.io/client-go/tools/reference"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
	draapi "github.com/frelon/k8s-radio/internal/dra"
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

	// SupplementalGroups contains the host HackRF group's GID, when available.
	SupplementalGroups []int64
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

	template, desiredPod, err := r.podForReceiver(receiver)
	if err != nil {
		return ctrl.Result{}, err
	}

	pod, ready, err := EnsureRadioResources(ctx, r.Client, r.Scheme, receiver, template, desiredPod)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !ready {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	logger.Info("Reconciled receiver Pod", "pod", pod.Name)
	if err := r.updateStatus(ctx, receiver, pod); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, nil
}

func (r *HackRFReceiverReconciler) podForReceiver(receiver *radiov1beta1.HackRFReceiver) (*resourcev1.ResourceClaimTemplate, *corev1.Pod, error) {
	if receiver.Spec.Frequency.Sign() <= 0 {
		return nil, nil, fmt.Errorf("frequency must be greater than zero")
	}

	sampleRate := hackRFDefaultSampleRate
	if receiver.Spec.SampleRate != nil {
		sampleRate = receiver.Spec.SampleRate.Value()
	}
	if sampleRate <= 0 {
		return nil, nil, fmt.Errorf("sample rate must be greater than zero")
	}

	frequency := receiver.Spec.Frequency.Value()
	request, err := draapi.ExactRequest(draapi.DeviceTypeHackRF, draapi.Requirements{
		Frequency:  &frequency,
		SampleRate: &sampleRate,
		Receive:    true,
	})
	if err != nil {
		return nil, nil, err
	}
	template := draapi.NewResourceClaimTemplate(receiver.Name, receiver.Namespace, request)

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

	pod := &corev1.Pod{
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Name:    "receiver",
					Image:   image,
					Command: []string{"/usr/local/bin/hackrf-receiver"},
					Args: []string{
						radioFrequencyFlag, strconv.FormatInt(frequency, 10),
						radioSampleRateFlag, strconv.FormatInt(sampleRate, 10),
						radioPortFlag, strconv.FormatInt(int64(listenPort), 10),
					},
					Ports:           ports,
					SecurityContext: nonRootContainerSecurityContext(),
				},
			},
		},
	}
	if err := draapi.AttachRadioClaim(pod, "receiver", template.Name); err != nil {
		return nil, nil, err
	}
	setSupplementalGroups(pod, r.SupplementalGroups)

	pod.Name = receiver.Name
	pod.Namespace = receiver.Namespace
	pod.Labels = map[string]string{
		"app.kubernetes.io/name":       "hackrfreceiver",
		"app.kubernetes.io/instance":   receiver.Name,
		"app.kubernetes.io/managed-by": "k8s-radio",
	}

	return template, pod, nil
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
		Owns(&resourcev1.ResourceClaimTemplate{}).
		Named("hackrfreceiver").
		Complete(r)
}
