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

// HackRFTransmitterSpec defines the desired state of HackRFTransmitter.
type HackRFTransmitterSpec struct {
	// Frequency is the radio frequency to transmit on.
	// +kubebuilder:validation:Required
	// +kubebuilder:example="100M"
	Frequency resource.Quantity `json:"frequency"`

	// SampleRate is the transmit sample rate. It defaults to 10 MHz.
	// +kubebuilder:default="10M"
	// +kubebuilder:example="2M"
	// +optional
	SampleRate *resource.Quantity `json:"sampleRate,omitempty"`

	// TxGain is the transmit gain applied by the HackRF. It defaults to 0 dB.
	// +kubebuilder:default="0"
	// +kubebuilder:example="14"
	// +optional
	TxGain *resource.Quantity `json:"txGain,omitempty"`

	// Source describes where the IQ samples to transmit come from. Exactly one
	// of Stream or File must be set.
	// +kubebuilder:validation:Required
	Source HackRFTransmitterSource `json:"source"`
}

// HackRFTransmitterSource selects the IQ sample source of a transmitter.
// Exactly one of Stream or File must be set.
type HackRFTransmitterSource struct {
	// Stream makes the transmitter listen for raw IQ samples pushed by a single
	// client over TCP. When the client disconnects, the transmitter Pod exits
	// so Kubernetes can restart the transmission cleanly.
	// +optional
	Stream *StreamSource `json:"stream,omitempty"`

	// File makes the transmitter stream IQ samples from a file made available
	// to the transmitter Pod.
	// +optional
	File *FileSource `json:"file,omitempty"`
}

// StreamSource listens for raw IQ samples pushed over TCP.
type StreamSource struct {
	// ContainerPort contains the port settings for the transmitter Pod.
	// The transmitter listens on TCP port 1234 when this field is omitted.
	// +optional
	ContainerPort *corev1.ContainerPort `json:"port,omitempty"`
}

// FileSource transmits IQ samples from a file mounted into the transmitter
// Pod. Exactly one of ConfigMap or PersistentVolumeClaim must be set.
type FileSource struct {
	// ConfigMap references a ConfigMap holding the IQ samples. Note that the
	// ConfigMap size limit (~1 MiB) restricts this to short transmissions.
	// +optional
	ConfigMap *corev1.ConfigMapKeySelector `json:"configMap,omitempty"`

	// PersistentVolumeClaim references an IQ sample file in a volume.
	// +optional
	PersistentVolumeClaim *PersistentVolumeClaimFileSource `json:"persistentVolumeClaim,omitempty"`

	// Repeat restarts the transmission from the beginning once the end of the
	// file is reached. It only applies to the File source.
	// +optional
	Repeat bool `json:"repeat,omitempty"`
}

// PersistentVolumeClaimFileSource references an IQ sample file in a
// PersistentVolumeClaim.
type PersistentVolumeClaimFileSource struct {
	// ClaimName is the name of the PersistentVolumeClaim holding the samples.
	// +kubebuilder:validation:Required
	ClaimName string `json:"claimName"`

	// Path is the path of the IQ sample file relative to the volume root.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:example="samples/cw.iq"
	Path string `json:"path"`
}

// HackRFTransmitterStatus defines the observed state of HackRFTransmitter.
type HackRFTransmitterStatus struct {
	// Conditions describe the state of the transmitter.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// State describes the current state of the transmitter.
	// +optional
	State HackRFTransmitterState `json:"state,omitempty"`

	// Pod is a reference to the underlying Pod.
	// +optional
	Pod *corev1.ObjectReference `json:"pod,omitempty"`
}

// HackRFTransmitterState is the state of a HackRF transmitter.
// +kubebuilder:validation:Enum=Waiting;Running;Failed
type HackRFTransmitterState string

const (
	HackRFTransmitterStateWaiting HackRFTransmitterState = "Waiting"
	HackRFTransmitterStateRunning HackRFTransmitterState = "Running"
	HackRFTransmitterStateFailed  HackRFTransmitterState = "Failed"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=".status.state"

// HackRFTransmitter is the Schema for the hackrftransmitters API
type HackRFTransmitter struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of HackRFTransmitter
	// +required
	Spec HackRFTransmitterSpec `json:"spec"`

	// status defines the observed state of HackRFTransmitter
	// +optional
	Status HackRFTransmitterStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// HackRFTransmitterList contains a list of HackRFTransmitter
type HackRFTransmitterList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []HackRFTransmitter `json:"items"`
}

func init() {
	SchemeBuilder.Register(&HackRFTransmitter{}, &HackRFTransmitterList{})
}
