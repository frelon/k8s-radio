package dra

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
)

func TestExactRequest(t *testing.T) {
	frequency := int64(101_900_000)
	sampleRate := int64(2_000_000)
	request, err := ExactRequest(DeviceTypeHackRF, Requirements{
		Frequency:  &frequency,
		SampleRate: &sampleRate,
		Receive:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if request.Name != RadioClaimName || request.Exactly == nil {
		t.Fatalf("unexpected request: %#v", request)
	}
	if request.Exactly.DeviceClassName != HackRFDeviceClass {
		t.Fatalf("device class = %q", request.Exactly.DeviceClassName)
	}
	if len(request.Exactly.Selectors) != 1 {
		t.Fatalf("selectors = %d", len(request.Exactly.Selectors))
	}
	expression := request.Exactly.Selectors[0].CEL.Expression
	for _, want := range []string{
		`device.attributes["frelon.se"].minFrequency <= 101900000`,
		`device.attributes["frelon.se"].maxFrequency >= 101900000`,
		`device.attributes["frelon.se"].minSampleRate <= 2000000`,
		`device.attributes["frelon.se"].maxSampleRate >= 2000000`,
		`device.attributes["frelon.se"].rxCapable == true`,
	} {
		if !strings.Contains(expression, want) {
			t.Errorf("expression %q does not contain %q", expression, want)
		}
	}
}

func TestSweepRequestUsesSweepFrequencyCapability(t *testing.T) {
	request, err := ExactRequest(DeviceTypeHackRF, Requirements{
		Range: &FrequencyRange{Start: 6_000_000_000, Stop: 7_000_000_000},
		Sweep: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	expression := request.Exactly.Selectors[0].CEL.Expression
	if !strings.Contains(expression, "maxSweepFrequency") {
		t.Fatalf("sweep selector does not use sweep capability: %q", expression)
	}
}

func TestAutoRequestUsesPrioritizedAlternatives(t *testing.T) {
	request := AutoRequest(Requirements{Receive: true})
	if len(request.FirstAvailable) != 2 {
		t.Fatalf("alternatives = %d", len(request.FirstAvailable))
	}
	if request.FirstAvailable[0].DeviceClassName != HackRFDeviceClass ||
		request.FirstAvailable[1].DeviceClassName != RtlSdrDeviceClass {
		t.Fatalf("unexpected alternatives: %#v", request.FirstAvailable)
	}
	if request.Exactly != nil {
		t.Fatal("auto request must not use exactly")
	}
}

func TestAttachRadioClaim(t *testing.T) {
	pod := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "receiver"}}}}
	if err := AttachRadioClaim(pod, "receiver", "receiver-claim"); err != nil {
		t.Fatal(err)
	}
	if len(pod.Spec.ResourceClaims) != 1 || pod.Spec.ResourceClaims[0].ResourceClaimTemplateName == nil ||
		*pod.Spec.ResourceClaims[0].ResourceClaimTemplateName != "receiver-claim" {
		t.Fatalf("pod claims = %#v", pod.Spec.ResourceClaims)
	}
	claims := pod.Spec.Containers[0].Resources.Claims
	if len(claims) != 1 || claims[0].Name != RadioClaimName || claims[0].Request != RadioClaimName {
		t.Fatalf("container claims = %#v", claims)
	}
	if err := AttachRadioClaim(pod, "receiver", "receiver-claim"); err != nil {
		t.Fatal(err)
	}
	if len(pod.Spec.ResourceClaims) != 1 || len(pod.Spec.Containers[0].Resources.Claims) != 1 {
		t.Fatal("attaching the same claim twice must be idempotent")
	}
	if err := AttachRadioClaim(pod, "missing", "receiver-claim"); err == nil {
		t.Fatal("expected an error for a missing container")
	}
}

func TestNewResourceClaimTemplate(t *testing.T) {
	request := resourcev1.DeviceRequest{Name: RadioClaimName}
	template := NewResourceClaimTemplate("receiver", "default", request)
	if template.APIVersion != resourcev1.SchemeGroupVersion.String() || template.Kind != "ResourceClaimTemplate" {
		t.Fatalf("unexpected type metadata: %#v", template.TypeMeta)
	}
	if template.Namespace != "default" || len(template.Spec.Spec.Devices.Requests) != 1 {
		t.Fatalf("unexpected template: %#v", template)
	}
}
