package v1beta1

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// CWBeaconSpec defines the desired state of CWBeacon.
type CWBeaconSpec struct {
	// Frequency is the HackRF center frequency. The CW tone is placed at
	// AudioFrequency above this center frequency.
	// +kubebuilder:validation:Required
	// +kubebuilder:example="144M"
	Frequency resource.Quantity `json:"frequency"`

	// Message is the text to transmit using Morse code. Letters, digits, spaces,
	// and common Morse punctuation are supported.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	// +kubebuilder:validation:Pattern="^[ -~]+$"
	// +kubebuilder:example="CQ K1ABC"
	Message string `json:"message"`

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

	// AudioFrequency is the CW tone offset above Frequency in Hz. It defaults to
	// 700 Hz and must be below half the sample rate.
	// +kubebuilder:default=700
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=10000000
	// +optional
	AudioFrequency *int32 `json:"audioFrequency,omitempty"`

	// WordsPerMinute is the Morse code sending speed. It defaults to 20 WPM and
	// must be between 1 and 100 WPM.
	// +kubebuilder:default=20
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	// +optional
	WordsPerMinute *int32 `json:"wordsPerMinute,omitempty"`
}

// CWBeaconStatus defines the observed state of CWBeacon.
type CWBeaconStatus struct {
	// Conditions describe the state of the beacon.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// State describes the current state of the beacon.
	// +optional
	State CWBeaconState `json:"state,omitempty"`

	// Transmitter is a reference to the child HackRFTransmitter.
	// +optional
	Transmitter *corev1.ObjectReference `json:"transmitter,omitempty"`

	// Modulator is a reference to the Pod generating and streaming IQ samples.
	// +optional
	Modulator *corev1.ObjectReference `json:"modulator,omitempty"`
}

// CWBeaconState is the state of a CW beacon.
// +kubebuilder:validation:Enum=Waiting;Running;Failed
type CWBeaconState string

const (
	CWBeaconStateWaiting CWBeaconState = "Waiting"
	CWBeaconStateRunning CWBeaconState = "Running"
	CWBeaconStateFailed  CWBeaconState = "Failed"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=".status.state"
// +kubebuilder:printcolumn:name="Message",type=string,JSONPath=".spec.message"

// CWBeacon is the Schema for the cwbeacons API.
type CWBeacon struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of CWBeacon
	// +required
	Spec CWBeaconSpec `json:"spec"`

	// status defines the observed state of CWBeacon
	// +optional
	Status CWBeaconStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// CWBeaconList contains a list of CWBeacon.
type CWBeaconList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []CWBeacon `json:"items"`
}

func init() {
	SchemeBuilder.Register(&CWBeacon{}, &CWBeaconList{})
}
