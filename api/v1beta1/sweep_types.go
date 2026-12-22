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

// SweepSpec defines the desired state of Sweep.
type SweepSpec struct {
	// Device selects the SDR hardware to sweep with. Exactly one of
	// HackRF or RtlSdr must be set.
	// +kubebuilder:validation:Required
	Device SweepDevice `json:"device"`

	// Range is the band of frequencies to sweep. Start must be less than
	// Stop.
	// +kubebuilder:validation:Required
	Range FrequencyRange `json:"range"`

	// BinWidth is the frequency resolution of the sweep in Hz. It defaults
	// to 100 kHz.
	// +kubebuilder:default="100k"
	// +kubebuilder:example="10k"
	// +optional
	BinWidth *resource.Quantity `json:"binWidth,omitempty"`

	// Duration stops the sweep after the given time. When omitted, the
	// sweep runs until the Sweep object is deleted.
	// +kubebuilder:example="5m"
	// +optional
	Duration *metav1.Duration `json:"duration,omitempty"`
}

// FrequencyRange is a band of frequencies between Start and Stop.
type FrequencyRange struct {
	// Start is the lowest frequency to sweep.
	// +kubebuilder:validation:Required
	// +kubebuilder:example="88M"
	Start resource.Quantity `json:"start"`

	// Stop is the highest frequency to sweep.
	// +kubebuilder:validation:Required
	// +kubebuilder:example="108M"
	Stop resource.Quantity `json:"stop"`
}

// SweepDevice selects the SDR hardware used by a Sweep. Exactly one of
// HackRF or RtlSdr must be set.
type SweepDevice struct {
	// HackRF sweeps with a HackRF device.
	// +optional
	HackRF *HackRFSweepDevice `json:"hackrf,omitempty"`

	// RtlSdr sweeps with an RTL-SDR device.
	// +optional
	RtlSdr *RtlSdrSweepDevice `json:"rtlSdr,omitempty"`
}

// HackRFSweepDevice holds HackRF-specific sweep settings.
type HackRFSweepDevice struct {
	// LnaGain is the RX LNA (IF) gain. It must be between 0 and 40 dB in
	// 8 dB steps. It defaults to 32 dB.
	// +kubebuilder:default="32"
	// +optional
	LnaGain *resource.Quantity `json:"lnaGain,omitempty"`

	// VgaGain is the RX VGA (baseband) gain. It must be between 0 and 62 dB
	// in 2 dB steps. It defaults to 20 dB.
	// +kubebuilder:default="20"
	// +optional
	VgaGain *resource.Quantity `json:"vgaGain,omitempty"`

	// Amp enables the RX RF amplifier of the HackRF.
	// +optional
	Amp bool `json:"amp,omitempty"`
}

// RtlSdrSweepDevice holds RTL-SDR-specific sweep settings.
type RtlSdrSweepDevice struct {
	// +kubebuilder:validation:Default=v4
	Version RtlSdrVersion `json:"version"`

	// Gain is the tuner gain in dB. It must not be negative. Tuner gain is
	// chosen automatically when this field is omitted.
	// +kubebuilder:example="20"
	// +optional
	Gain *resource.Quantity `json:"gain,omitempty"`
}

// SweepStatus defines the observed state of Sweep.
type SweepStatus struct {
	// Conditions describe the state of the sweep.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// State describes the current state of the sweep.
	// +optional
	State SweepState `json:"state,omitempty"`

	// Pod is a reference to the underlying Sweep Pod.
	// +optional
	Pod *corev1.ObjectReference `json:"pod,omitempty"`
}

// SweepState is the state of a Sweep.
// +kubebuilder:validation:Enum=Waiting;Running;Completed;Failed
type SweepState string

const (
	SweepStateWaiting   SweepState = "Waiting"
	SweepStateRunning   SweepState = "Running"
	SweepStateCompleted SweepState = "Completed"
	SweepStateFailed    SweepState = "Failed"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=".status.state"
// +kubebuilder:printcolumn:name="Range",type=string,JSONPath=".spec.range"

// Sweep is the Schema for the sweeps API
type Sweep struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Sweep
	// +required
	Spec SweepSpec `json:"spec"`

	// status defines the observed state of Sweep
	// +optional
	Status SweepStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// SweepList contains a list of Sweep
type SweepList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Sweep `json:"items"`
}
