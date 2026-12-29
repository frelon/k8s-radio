package controller

const (
	radioFrequencyFlag  = "--frequency"
	radioSampleRateFlag = "--sample-rate"
	radioPortFlag       = "--port"
	modulatorHostFlag   = "--host"

	modulatorContainerName = "modulator"

	beaconResourcesPendingMessage   = "Waiting for transmitter and modulator Pods to run"
	beaconModulatorCompletedMessage = "Modulator Pod completed unexpectedly"
)
