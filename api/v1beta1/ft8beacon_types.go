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

// FT8BeaconMessage selects the standard FT8 message assembled from the
// beacon's callsign and location fields.
// +kubebuilder:validation:Enum=CQ;QSO;RR73;"73"
type FT8BeaconMessage string

const (
	FT8BeaconMessageCQ   FT8BeaconMessage = "CQ"
	FT8BeaconMessageQSO  FT8BeaconMessage = "QSO"
	FT8BeaconMessageRR73 FT8BeaconMessage = "RR73"
	FT8BeaconMessage73   FT8BeaconMessage = "73"
)

// FT8BeaconSpec defines the desired state of FT8Beacon.
type FT8BeaconSpec struct {
	// Frequency is the HackRF center frequency. The FT8 audio signal is placed
	// at AudioFrequency above this center frequency.
	// +kubebuilder:validation:Required
	// +kubebuilder:example="144M"
	Frequency resource.Quantity `json:"frequency"`

	// Callsign is the amateur radio callsign transmitted by the beacon.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=11
	// +kubebuilder:validation:Pattern="^[A-Za-z0-9/]+$"
	// +kubebuilder:example="K1ABC"
	Callsign string `json:"callsign"`

	// GridLocator is the four-character Maidenhead grid locator transmitted by
	// the beacon. FT8's standard message format carries a four-character grid.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern="^[A-Za-z]{2}[0-9]{2}$"
	// +kubebuilder:example="FN42"
	GridLocator string `json:"gridLocator"`

	// Message selects how the standard FT8 message is assembled. CQ transmits
	// "CQ <callsign> <gridLocator>". QSO transmits "<callsign>
	// <recipientCallsign> <report>". RR73 and 73 transmit
	// "<recipientCallsign> <callsign> RR73" and "<recipientCallsign>
	// <callsign> 73", respectively.
	// +kubebuilder:default="CQ"
	// +optional
	Message FT8BeaconMessage `json:"message,omitempty"`

	// RecipientCallsign is required for QSO, RR73, and 73 messages.
	// +kubebuilder:validation:MaxLength=11
	// +kubebuilder:validation:Pattern="^[A-Za-z0-9/]*$"
	// +optional
	RecipientCallsign string `json:"recipientCallsign,omitempty"`

	// Report is the signal report or grid locator used by a QSO message. It is
	// required when Message is QSO.
	// +kubebuilder:validation:MaxLength=15
	// +optional
	Report string `json:"report,omitempty"`

	// SampleRate is the HackRF sample rate. It defaults to 2 MHz and must be
	// between 2 and 20 MHz.
	// +kubebuilder:default="2M"
	// +kubebuilder:example="2M"
	// +optional
	SampleRate *resource.Quantity `json:"sampleRate,omitempty"`

	// TxGain is the transmit gain applied by the HackRF. It defaults to 0 dB.
	// +kubebuilder:default="0"
	// +kubebuilder:example="14"
	// +optional
	TxGain *resource.Quantity `json:"txGain,omitempty"`

	// AudioFrequency is the FT8 audio offset above Frequency. It defaults to
	// 1500 Hz and must be between 80 and 4920 Hz.
	// +kubebuilder:default=1500
	// +kubebuilder:validation:Minimum=80
	// +kubebuilder:validation:Maximum=4920
	// +optional
	AudioFrequency *int32 `json:"audioFrequency,omitempty"`
}

// FT8BeaconStatus defines the observed state of FT8Beacon.
type FT8BeaconStatus struct {
	// Conditions describe the state of the beacon.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// State describes the current state of the beacon.
	// +optional
	State FT8BeaconState `json:"state,omitempty"`

	// Transmitter is a reference to the child HackRFTransmitter.
	// +optional
	Transmitter *corev1.ObjectReference `json:"transmitter,omitempty"`

	// Modulator is a reference to the Pod generating and streaming IQ samples.
	// +optional
	Modulator *corev1.ObjectReference `json:"modulator,omitempty"`
}

// FT8BeaconState is the state of an FT8 beacon.
// +kubebuilder:validation:Enum=Waiting;Running;Failed
type FT8BeaconState string

const (
	FT8BeaconStateWaiting FT8BeaconState = "Waiting"
	FT8BeaconStateRunning FT8BeaconState = "Running"
	FT8BeaconStateFailed  FT8BeaconState = "Failed"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=".status.state"
// +kubebuilder:printcolumn:name="Message",type=string,JSONPath=".spec.message"

// FT8Beacon is the Schema for the ft8beacons API.
type FT8Beacon struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of FT8Beacon
	// +required
	Spec FT8BeaconSpec `json:"spec"`

	// status defines the observed state of FT8Beacon
	// +optional
	Status FT8BeaconStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// FT8BeaconList contains a list of FT8Beacon.
type FT8BeaconList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []FT8Beacon `json:"items"`
}

func init() {
	SchemeBuilder.Register(&FT8Beacon{}, &FT8BeaconList{})
}
