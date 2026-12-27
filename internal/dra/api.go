// Package dra contains the Kubernetes DRA contract shared by the radio
// controllers and the node-local driver.
package dra

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
)

const (
	// DriverName is the single DRA driver used for both supported radio
	// families. DeviceClass selectors distinguish their capabilities.
	DriverName = "radio.frelon.se"

	HackRFDeviceClass     = "hackrf.frelon.se"
	RtlSdrDeviceClass     = "rtl-sdr.frelon.se"
	RadioClaimName        = "radio"
	AttributeDomain       = "frelon.se"
	TypeAttribute         = "frelon.se/type"
	SerialAttribute       = "frelon.se/serial"
	ModelAttribute        = "frelon.se/model"
	MinFrequencyAttr      = "frelon.se/minFrequency"
	MaxFrequencyAttr      = "frelon.se/maxFrequency"
	MaxSweepFrequencyAttr = "frelon.se/maxSweepFrequency"
	MinSampleRateAttr     = "frelon.se/minSampleRate"
	MaxSampleRateAttr     = "frelon.se/maxSampleRate"
	RxCapableAttr         = "frelon.se/rxCapable"
	TxCapableAttr         = "frelon.se/txCapable"
	BusAttribute          = "frelon.se/bus"
	DeviceAttribute       = "frelon.se/device"
	DevicePathAttr        = "frelon.se/devicePath"
	VendorIDAttr          = "frelon.se/vendorID"
	ProductIDAttr         = "frelon.se/productID"
)

// DeviceType identifies a supported radio family.
type DeviceType string

const (
	DeviceTypeHackRF DeviceType = "hackrf"
	DeviceTypeRtlSdr DeviceType = "rtl-sdr"
)

// FrequencyRange is an inclusive frequency range in Hz.
type FrequencyRange struct {
	Start int64
	Stop  int64
}

// Requirements describes the hardware capabilities needed by a workload.
// Frequency and Range are alternative ways to express a tuning requirement.
// Receive and Transmit add direction checks when true.
type Requirements struct {
	Frequency  *int64
	Range      *FrequencyRange
	SampleRate *int64
	Receive    bool
	Transmit   bool
	// Sweep uses the device's sweep-specific upper frequency capability.
	Sweep bool
}

// HashID returns a short deterministic identifier for an opaque value.
func HashID(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:4])
}

// PoolID returns the short identifier used to scope driver state and files to
// one resource pool.
func PoolID(poolName string) string {
	return HashID(poolName)
}

// DeviceClassName returns the DeviceClass for a radio family.
func DeviceClassName(deviceType DeviceType) (string, error) {
	switch deviceType {
	case DeviceTypeHackRF:
		return HackRFDeviceClass, nil
	case DeviceTypeRtlSdr:
		return RtlSdrDeviceClass, nil
	default:
		return "", fmt.Errorf("unsupported radio device type %q", deviceType)
	}
}

// ExactRequest requests one device from a specific radio family.
func ExactRequest(deviceType DeviceType, requirements Requirements) (resourcev1.DeviceRequest, error) {
	className, err := DeviceClassName(deviceType)
	if err != nil {
		return resourcev1.DeviceRequest{}, err
	}

	return resourcev1.DeviceRequest{
		Name: RadioClaimName,
		Exactly: &resourcev1.ExactDeviceRequest{
			DeviceClassName: className,
			Selectors:       capabilitySelectors(requirements),
		},
	}, nil
}

// AutoRequest requests one device, trying HackRF before RTL-SDR. Each
// alternative has the same capability requirements as the exact request.
func AutoRequest(requirements Requirements) resourcev1.DeviceRequest {
	selectors := capabilitySelectors(requirements)
	return resourcev1.DeviceRequest{
		Name: RadioClaimName,
		FirstAvailable: []resourcev1.DeviceSubRequest{
			{
				Name:            "hackrf",
				DeviceClassName: HackRFDeviceClass,
				Selectors:       selectors,
			},
			{
				Name:            "rtl-sdr",
				DeviceClassName: RtlSdrDeviceClass,
				Selectors:       selectors,
			},
		},
	}
}

// NewResourceClaimTemplate builds the namespaced template used by a radio Pod.
func NewResourceClaimTemplate(name, namespace string, request resourcev1.DeviceRequest) *resourcev1.ResourceClaimTemplate {
	return &resourcev1.ResourceClaimTemplate{
		APIVersion: resourcev1.SchemeGroupVersion.String(),
		Kind:       "ResourceClaimTemplate",
		Name:       name,
		Namespace:  namespace,
		Spec: resourcev1.ResourceClaimTemplateSpec{
			Spec: resourcev1.ResourceClaimSpec{
				Devices: resourcev1.DeviceClaim{
					Requests: []resourcev1.DeviceRequest{request},
				},
			},
		},
	}
}

// AttachRadioClaim makes a template-generated claim available to one container.
func AttachRadioClaim(pod *corev1.Pod, containerName, templateName string) error {
	if templateName == "" {
		return fmt.Errorf("resource claim template name must not be empty")
	}

	containerIndex := -1
	for i := range pod.Spec.Containers {
		if pod.Spec.Containers[i].Name == containerName {
			containerIndex = i
			break
		}
	}
	if containerIndex < 0 {
		return fmt.Errorf("container %q not found", containerName)
	}

	claimFound := false
	for i := range pod.Spec.ResourceClaims {
		if pod.Spec.ResourceClaims[i].Name == RadioClaimName {
			pod.Spec.ResourceClaims[i].ResourceClaimTemplateName = &templateName
			claimFound = true
			break
		}
	}
	if !claimFound {
		pod.Spec.ResourceClaims = append(pod.Spec.ResourceClaims, corev1.PodResourceClaim{
			Name:                      RadioClaimName,
			ResourceClaimTemplateName: &templateName,
		})
	}

	containerClaims := &pod.Spec.Containers[containerIndex].Resources.Claims
	for i := range *containerClaims {
		if (*containerClaims)[i].Name == RadioClaimName {
			(*containerClaims)[i].Request = RadioClaimName
			return nil
		}
	}
	*containerClaims = append(*containerClaims, corev1.ResourceClaim{Name: RadioClaimName, Request: RadioClaimName})
	return nil
}

func capabilitySelectors(requirements Requirements) []resourcev1.DeviceSelector {
	terms := make([]string, 0, 5)
	attribute := func(name string) string {
		return fmt.Sprintf("device.attributes[%q].%s", AttributeDomain, name)
	}

	maxFrequencyAttribute := "maxFrequency"
	if requirements.Sweep {
		maxFrequencyAttribute = "maxSweepFrequency"
	}
	if requirements.Frequency != nil {
		frequency := strconv.FormatInt(*requirements.Frequency, 10)
		terms = append(terms,
			attribute("minFrequency")+" <= "+frequency,
			attribute(maxFrequencyAttribute)+" >= "+frequency,
		)
	}
	if requirements.Range != nil {
		terms = append(terms,
			attribute("minFrequency")+" <= "+strconv.FormatInt(requirements.Range.Start, 10),
			attribute(maxFrequencyAttribute)+" >= "+strconv.FormatInt(requirements.Range.Stop, 10),
		)
	}
	if requirements.SampleRate != nil {
		sampleRate := strconv.FormatInt(*requirements.SampleRate, 10)
		terms = append(terms,
			attribute("minSampleRate")+" <= "+sampleRate,
			attribute("maxSampleRate")+" >= "+sampleRate,
		)
	}
	if requirements.Receive {
		terms = append(terms, attribute("rxCapable")+" == true")
	}
	if requirements.Transmit {
		terms = append(terms, attribute("txCapable")+" == true")
	}
	if len(terms) == 0 {
		return nil
	}

	return []resourcev1.DeviceSelector{{
		CEL: &resourcev1.CELDeviceSelector{Expression: strings.Join(terms, " && ")},
	}}
}
