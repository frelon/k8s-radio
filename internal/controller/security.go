package controller

import corev1 "k8s.io/api/core/v1"

const (
	nonRootUserID     = int64(65532)
	dropAllCapability = "ALL"
)

// nonRootContainerSecurityContext returns a restrictive security context for
// unprivileged containers.
func nonRootContainerSecurityContext() *corev1.SecurityContext {
	runAsNonRoot := true
	readOnlyRootFilesystem := true
	allowPrivilegeEscalation := false
	userID := nonRootUserID

	return &corev1.SecurityContext{
		RunAsNonRoot:             &runAsNonRoot,
		RunAsUser:                &userID,
		ReadOnlyRootFilesystem:   &readOnlyRootFilesystem,
		AllowPrivilegeEscalation: &allowPrivilegeEscalation,
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{dropAllCapability},
		},
	}
}

// setSupplementalGroups grants the pod the host device group's GID so an
// unprivileged container can open the allocated USB device.
func setSupplementalGroups(pod *corev1.Pod, groups []int64) {
	if len(groups) == 0 {
		return
	}
	if pod.Spec.SecurityContext == nil {
		pod.Spec.SecurityContext = &corev1.PodSecurityContext{}
	}
	pod.Spec.SecurityContext.SupplementalGroups = append([]int64(nil), groups...)
}
