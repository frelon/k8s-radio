package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	// RadioConfigHashAnnotation records the desired allocation and Pod spec so
	// immutable DRA objects can be replaced safely when the CR changes.
	RadioConfigHashAnnotation = "radio.frelon.se/config-hash"
)

// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaimtemplates,verbs=get;list;watch;create;delete
// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaims,verbs=get;list;watch

// EnsureRadioResources creates the owned claim template and Pod, or returns
// ready=false after deleting objects that need to be replaced. The returned
// Pod is either the existing matching Pod or the newly created Pod.
func EnsureRadioResources(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	owner metav1.Object,
	template *resourcev1.ResourceClaimTemplate,
	pod *corev1.Pod,
) (*corev1.Pod, bool, error) {
	if owner == nil {
		return nil, false, fmt.Errorf("radio resource owner must not be nil")
	}

	hash, err := radioConfigHash(template, pod)
	if err != nil {
		return nil, false, err
	}
	setRadioConfigHash(template, hash)
	setRadioConfigHash(pod, hash)

	currentPod := &corev1.Pod{}
	podErr := c.Get(ctx, client.ObjectKeyFromObject(pod), currentPod)
	if podErr != nil && !apierrors.IsNotFound(podErr) {
		return nil, false, fmt.Errorf("get radio Pod: %w", podErr)
	}
	podExists := podErr == nil
	if podExists && !metav1.IsControlledBy(currentPod, owner) {
		return nil, false, fmt.Errorf("radio Pod %q is not controlled by the owner", currentPod.Name)
	}

	currentTemplate := &resourcev1.ResourceClaimTemplate{}
	templateErr := c.Get(ctx, client.ObjectKeyFromObject(template), currentTemplate)
	if templateErr != nil && !apierrors.IsNotFound(templateErr) {
		return nil, false, fmt.Errorf("get radio ResourceClaimTemplate: %w", templateErr)
	}
	templateExists := templateErr == nil
	if templateExists && !metav1.IsControlledBy(currentTemplate, owner) {
		return nil, false, fmt.Errorf("radio ResourceClaimTemplate %q is not controlled by the owner", currentTemplate.Name)
	}

	podNeedsReplacement := podExists && (currentPod.DeletionTimestamp != nil || currentPod.Annotations[RadioConfigHashAnnotation] != hash)
	templateNeedsReplacement := templateExists && (currentTemplate.DeletionTimestamp != nil || currentTemplate.Annotations[RadioConfigHashAnnotation] != hash)
	if podNeedsReplacement || templateNeedsReplacement {
		wait, err := replaceRadioResources(ctx, c, currentPod, currentTemplate, podExists, templateExists, client.ObjectKeyFromObject(pod), client.ObjectKeyFromObject(template))
		if err != nil {
			return nil, false, err
		}
		if wait {
			// Deletion is asynchronous. Wait until both objects are confirmed
			// absent before creating their replacements.
			return nil, false, nil
		}
		templateExists = false
		podExists = false
	}

	if !templateExists {
		if err := createRadioTemplate(ctx, c, scheme, owner, template); err != nil {
			if apierrors.IsAlreadyExists(err) {
				return nil, false, nil
			}
			return nil, false, err
		}
	}

	if podExists {
		return currentPod, true, nil
	}
	if err := createRadioPod(ctx, c, scheme, owner, pod); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return pod, true, nil
}

func replaceRadioResources(
	ctx context.Context,
	c client.Client,
	currentPod *corev1.Pod,
	currentTemplate *resourcev1.ResourceClaimTemplate,
	podExists, templateExists bool,
	podKey, templateKey client.ObjectKey,
) (bool, error) {
	if podExists {
		if err := c.Delete(ctx, currentPod); err != nil && !apierrors.IsNotFound(err) {
			return false, fmt.Errorf("delete replaced radio Pod: %w", err)
		}
	}
	if templateExists {
		if err := c.Delete(ctx, currentTemplate); err != nil && !apierrors.IsNotFound(err) {
			return false, fmt.Errorf("delete replaced radio ResourceClaimTemplate: %w", err)
		}
	}
	return radioObjectsExist(ctx, c, podKey, templateKey)
}

func radioObjectsExist(ctx context.Context, c client.Client, podKey, templateKey client.ObjectKey) (bool, error) {
	existingPod := &corev1.Pod{}
	if err := c.Get(ctx, podKey, existingPod); err == nil {
		return true, nil
	} else if !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("check replaced radio Pod: %w", err)
	}

	existingTemplate := &resourcev1.ResourceClaimTemplate{}
	if err := c.Get(ctx, templateKey, existingTemplate); err == nil {
		return true, nil
	} else if !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("check replaced radio ResourceClaimTemplate: %w", err)
	}
	return false, nil
}

func createRadioTemplate(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	owner metav1.Object,
	template *resourcev1.ResourceClaimTemplate,
) error {
	if err := controllerutil.SetControllerReference(owner, template, scheme); err != nil {
		return fmt.Errorf("set ResourceClaimTemplate owner: %w", err)
	}
	if err := c.Create(ctx, template); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return err
		}
		return fmt.Errorf("create radio ResourceClaimTemplate: %w", err)
	}
	return nil
}

func createRadioPod(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	owner metav1.Object,
	pod *corev1.Pod,
) error {
	if err := controllerutil.SetControllerReference(owner, pod, scheme); err != nil {
		return fmt.Errorf("set radio Pod owner: %w", err)
	}
	if err := c.Create(ctx, pod); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return err
		}
		return fmt.Errorf("create radio Pod: %w", err)
	}
	return nil
}

func radioConfigHash(template *resourcev1.ResourceClaimTemplate, pod *corev1.Pod) (string, error) {
	payload := struct {
		Template resourcev1.ResourceClaimTemplateSpec `json:"template"`
		Pod      corev1.PodSpec                       `json:"pod"`
	}{
		Template: template.Spec,
		Pod:      pod.Spec,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal radio configuration: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func setRadioConfigHash(object metav1.Object, hash string) {
	annotations := object.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[RadioConfigHashAnnotation] = hash
	object.SetAnnotations(annotations)
}
