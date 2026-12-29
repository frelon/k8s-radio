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

// SSTVMode identifies an SSTV encoding mode.
// +kubebuilder:validation:Enum=martin-m1
type SSTVMode string

const (
	// SSTVModeMartinM1 selects the Martin M1 color SSTV mode.
	SSTVModeMartinM1 SSTVMode = "martin-m1"
)

// SSTVTransmitterSpec defines the desired state of SSTVTransmitter.
type SSTVTransmitterSpec struct {
	// Frequency is the HackRF center frequency. SSTV audio tones are generated
	// as complex baseband offsets from this frequency.
	// +kubebuilder:validation:Required
	// +kubebuilder:example="144M"
	Frequency resource.Quantity `json:"frequency"`

	// SampleRate is the HackRF transmit sample rate. It defaults to 2 MHz and
	// must be between 2 and 20 MHz.
	// +kubebuilder:default="2M"
	// +kubebuilder:example="2M"
	// +optional
	SampleRate *resource.Quantity `json:"sampleRate,omitempty"`

	// TxGain is the transmit gain applied by the HackRF. It defaults to 0 dB.
	// +kubebuilder:default="0"
	// +kubebuilder:example="14"
	// +optional
	TxGain *resource.Quantity `json:"txGain,omitempty"`

	// Mode selects the SSTV encoding mode. Only Martin M1 is supported initially.
	// +kubebuilder:default="martin-m1"
	// +optional
	Mode SSTVMode `json:"mode,omitempty"`

	// Image is the JPEG or PNG image to transmit. Exactly one of ConfigMap or
	// PersistentVolumeClaim must be set. Transmission repeats continuously.
	// +kubebuilder:validation:Required
	Image SSTVImageSource `json:"image"`
}

// SSTVImageSource selects the image file made available to the modulator Pod.
// Exactly one of ConfigMap or PersistentVolumeClaim must be set.
type SSTVImageSource struct {
	// ConfigMap references a ConfigMap containing the image. ConfigMap binaryData
	// can be used for binary images, but its approximately 1 MiB size limit
	// restricts this option to small images.
	// +optional
	ConfigMap *corev1.ConfigMapKeySelector `json:"configMap,omitempty"`

	// PersistentVolumeClaim references an image file in a volume.
	// +optional
	PersistentVolumeClaim *PersistentVolumeClaimFileSource `json:"persistentVolumeClaim,omitempty"`
}

// SSTVTransmitterStatus defines the observed state of SSTVTransmitter.
type SSTVTransmitterStatus struct {
	// Conditions describe the state of the transmitter.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// State describes the current state of the transmitter.
	// +optional
	State SSTVTransmitterState `json:"state,omitempty"`

	// Transmitter is a reference to the child HackRFTransmitter.
	// +optional
	Transmitter *corev1.ObjectReference `json:"transmitter,omitempty"`

	// Modulator is a reference to the Pod generating and streaming I/Q samples.
	// +optional
	Modulator *corev1.ObjectReference `json:"modulator,omitempty"`
}

// SSTVTransmitterState is the state of an SSTV transmitter.
// +kubebuilder:validation:Enum=Waiting;Running;Failed
type SSTVTransmitterState string

const (
	SSTVTransmitterStateWaiting SSTVTransmitterState = "Waiting"
	SSTVTransmitterStateRunning SSTVTransmitterState = "Running"
	SSTVTransmitterStateFailed  SSTVTransmitterState = "Failed"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=".status.state"
// +kubebuilder:printcolumn:name="Mode",type=string,JSONPath=".spec.mode"

// SSTVTransmitter is the Schema for the sstvtransmitters API.
type SSTVTransmitter struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of SSTVTransmitter
	// +required
	Spec SSTVTransmitterSpec `json:"spec"`

	// status defines the observed state of SSTVTransmitter
	// +optional
	Status SSTVTransmitterStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// SSTVTransmitterList contains a list of SSTVTransmitter.
type SSTVTransmitterList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []SSTVTransmitter `json:"items"`
}

func init() {
	SchemeBuilder.Register(&SSTVTransmitter{}, &SSTVTransmitterList{})
}
