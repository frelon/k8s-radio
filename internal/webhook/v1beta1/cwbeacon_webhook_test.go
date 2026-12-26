package v1beta1

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
)

func validCWBeacon() *radiov1beta1.CWBeacon {
	return &radiov1beta1.CWBeacon{
		Name: "cw-test", Namespace: "default",
		Spec: radiov1beta1.CWBeaconSpec{
			Frequency: resource.MustParse("144M"),
			Message:   "CQ K1ABC",
		},
	}
}

func TestCWBeaconDefaulter(t *testing.T) {
	beacon := validCWBeacon()
	if err := (&CWBeaconCustomDefaulter{}).Default(context.Background(), beacon); err != nil {
		t.Fatalf("Default() error = %v", err)
	}
	if beacon.Spec.SampleRate == nil || beacon.Spec.SampleRate.Value() != 2_000_000 {
		t.Errorf("sampleRate = %v, want 2M", beacon.Spec.SampleRate)
	}
	if beacon.Spec.TxGain == nil || beacon.Spec.TxGain.Value() != 0 {
		t.Errorf("txGain = %v, want 0", beacon.Spec.TxGain)
	}
	if beacon.Spec.AudioFrequency == nil || *beacon.Spec.AudioFrequency != 700 {
		t.Errorf("audioFrequency = %v, want 700", beacon.Spec.AudioFrequency)
	}
	if beacon.Spec.WordsPerMinute == nil || *beacon.Spec.WordsPerMinute != 20 {
		t.Errorf("wordsPerMinute = %v, want 20", beacon.Spec.WordsPerMinute)
	}
}

func TestCWBeaconValidator(t *testing.T) {
	validator := &CWBeaconCustomValidator{}
	if _, err := validator.ValidateCreate(context.Background(), validCWBeacon()); err != nil {
		t.Fatalf("ValidateCreate() error = %v", err)
	}

	for _, test := range []struct {
		name   string
		mutate func(*radiov1beta1.CWBeacon)
	}{
		{name: "empty message", mutate: func(beacon *radiov1beta1.CWBeacon) { beacon.Spec.Message = " " }},
		{name: "unsupported character", mutate: func(beacon *radiov1beta1.CWBeacon) { beacon.Spec.Message = "CQ ☃" }},
		{name: "invalid frequency", mutate: func(beacon *radiov1beta1.CWBeacon) { beacon.Spec.Frequency = resource.MustParse("1") }},
		{name: "invalid speed", mutate: func(beacon *radiov1beta1.CWBeacon) {
			speed := int32(0)
			beacon.Spec.WordsPerMinute = &speed
		}},
		{name: "invalid tone", mutate: func(beacon *radiov1beta1.CWBeacon) {
			tone := int32(1_000_000)
			beacon.Spec.AudioFrequency = &tone
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			beacon := validCWBeacon()
			test.mutate(beacon)
			if _, err := validator.ValidateCreate(context.Background(), beacon); err == nil {
				t.Fatal("expected validation to fail")
			}
		})
	}
}
