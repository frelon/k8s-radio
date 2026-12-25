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
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// HackRFReceiverSpec defines the desired state of HackRFReceiver.
type HackRFReceiverSpec struct {
	// Frequency is the radio frequency to tune the receiver to.
	// +kubebuilder:validation:Required
	// +kubebuilder:example="100M"
	Frequency resource.Quantity `json:"frequency"`

	// SampleRate is the receive sample rate. It defaults to 10 MHz.
	// +kubebuilder:default="10M"
	// +kubebuilder:example="2M"
	// +optional
	SampleRate *resource.Quantity `json:"sampleRate,omitempty"`

	// ContainerPort contains the port settings for the streaming Pod.
	// The receiver listens on TCP port 1234 when this field is omitted.
	// +optional
	ContainerPort *corev1.ContainerPort `json:"port,omitempty"`
}

// HackRFReceiverStatus defines the observed state of HackRFReceiver.
type HackRFReceiverStatus struct {
	// Conditions describe the state of the receiver.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// State describes the current state of the receiver.
	// +optional
	State HackRFReceiverState `json:"state,omitempty"`

	// Pod is a reference to the underlying Pod.
	// +optional
	Pod *corev1.ObjectReference `json:"pod,omitempty"`
}

// HackRFReceiverState is the state of a HackRF receiver.
// +kubebuilder:validation:Enum=Waiting;Running;Failed
type HackRFReceiverState string

const (
	HackRFStateWaiting HackRFReceiverState = "Waiting"
	HackRFStateRunning HackRFReceiverState = "Running"
	HackRFStateFailed  HackRFReceiverState = "Failed"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=".status.state"

// HackRFReceiver is the Schema for the hackrfreceivers API
type HackRFReceiver struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of HackRFReceiver
	// +required
	Spec HackRFReceiverSpec `json:"spec"`

	// status defines the observed state of HackRFReceiver
	// +optional
	Status HackRFReceiverStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// HackRFReceiverList contains a list of HackRFReceiver
type HackRFReceiverList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []HackRFReceiver `json:"items"`
}

func init() {
	SchemeBuilder.Register(&HackRFReceiver{}, &HackRFReceiverList{})
}
