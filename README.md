# K8s radio

An operator that exposes SDR devices to your Kubernetes cluster using Dynamic Resource Allocation (DRA).

## Quickstart

This will:

- Spin up a kind cluster
- Build the container images
- Load the images into the kind cluster
- Install cert-manager (required by the admission webhooks)
- Deploy the manager, DRA driver and sample receivers

```
make cluster
make docker-build
make cluster-load
make install-cert-manager
make deploy
```

A sample RtlSdrReceiver that will tune to 101.9Mhz and expose the I/Q stream on the host-port 1234. Set `RTLSDR_IMG` to override the default `rtl-sdr:dev` streaming image.

```yml
apiVersion: radio.frelon.se/v1beta1
kind: RtlSdrReceiver
metadata:
  name: rtlsdrreceiver-sample
spec:
  version: v3
  frequency: "101.9M"
  port:
    containerPort: 1234
    hostPort: 1234
    protocol: TCP
```

At manager startup, the controller reads the host's `/etc/group` through a read-only mount and looks up the `rtlsdr` and `hackrf` groups. When found, the corresponding GID is added to the relevant receiver, transmitter, and sweep Pods as a supplemental group so non-root USB access works with the host's udev device permissions. If a group or the group file is unavailable, the manager logs a warning and continues without that supplemental group.

## DRA allocation

The default deployment uses Kubernetes DRA exclusively; the legacy device-plugin implementation has been removed. It requires Kubernetes 1.38 or later, DRA enabled on the control plane and kubelets, and a container runtime with CDI support. The `dra-driver` DaemonSet discovers HackRF and RTL-SDR USB devices, publishes `ResourceSlice` objects, and prepares exclusive CDI access for each allocated Pod. The node agent uses UID 0 only to write root-owned kubelet/CDI directories; it runs without `privileged` mode, with all capabilities dropped and no privilege escalation. Workload Pods remain non-root.

Each radio-owning custom resource creates an owned `ResourceClaimTemplate` and references it from its Pod. Hardware-specific resources request their corresponding DeviceClass. A common demodulator can use a prioritized `firstAvailable` request to select HackRF first and RTL-SDR second when both are compatible. Allocation is decided per Pod by the scheduler; an existing Pod is not migrated when devices change.

Device allocation is **exclusive**. Frequency-based sharing, shared raw USB claims, and an IQ broker or proxy are not implemented. Multiple listeners must use separate radios until that functionality is added.

A sample `HackRFReceiver` tunes a HackRF One to 100 MHz at 2 MS/s and exposes its receive-only I/Q stream on host-port 1235. The controller creates a DRA ResourceClaimTemplate for one HackRF device, allowing the scheduler to allocate the USB device exclusively to the streaming Pod.

```yml
apiVersion: radio.frelon.se/v1beta1
kind: HackRFReceiver
metadata:
  name: hackrfreceiver-sample
spec:
  frequency: "100M"
  sampleRate: "2M"
  port:
    containerPort: 1235
    hostPort: 1235
    protocol: TCP
```

`frequency` is required. `sampleRate` defaults to 10 MHz, and the receiver listens on TCP port 1234 when `port` is omitted. The runtime defaults to 32 dB LNA gain and 20 dB VGA gain. Set `HACKRF_IMG` to override the default `hackrf:dev` streaming image.

A sample `HackRFTransmitter` tunes a HackRF One to 100 MHz at 2 MS/s and transmits raw I/Q samples pushed by a client over TCP. The controller claims one HackRF device through DRA; since the HackRF One is half-duplex, only one receiver or transmitter Pod can hold a given radio at a time.

```yml
apiVersion: radio.frelon.se/v1beta1
kind: HackRFTransmitter
metadata:
  name: hackrftransmitter-sample
spec:
  frequency: "100M"
  sampleRate: "2M"
  txGain: "0"
  source:
    stream:
      port:
        containerPort: 1234
        hostPort: 1234
        protocol: TCP
```

Connect and stream pre-generated samples:

```sh
cat beacon.iq | nc localhost 1234
```

The transmitter can also stream a sample file inside the cluster. Exactly one of `configMap` or `persistentVolumeClaim` must be given, and `repeat: true` loops the recording:

```yml
apiVersion: radio.frelon.se/v1beta1
kind: HackRFTransmitter
metadata:
  name: hackrftransmitter-beacon-sample
spec:
  frequency: "433.9M"
  sampleRate: "2M"
  txGain: "0"
  source:
    file:
      configMap:
        name: hackrf-samples
        key: beacon.iq
      repeat: true
```

`frequency` is required and must sit within 1 MHz–6 GHz. `sampleRate` defaults to 10 MHz and must stay within 2–20 MHz, `txGain` defaults to 0 dB and accepts 0–47 dB. A validating webhook enforces these ranges and the source rules at admission time, which requires cert-manager on the target cluster (`make install-cert-manager`). Set `HACKRF_IMG` to override the default `hackrf:dev` streaming image.

> **WARNING**: Transmitting on radio frequencies is regulated. You are responsible for making
> sure you are licensed and permitted to use the selected frequency and power in your
> jurisdiction. The default `txGain` of 0 dB keeps transmissions low-power by default.

## FT8 beacon

An `FT8Beacon` assembles a standard FT8 message from structured spec fields, modulates it in a dedicated Pod, and streams signed 8-bit I/Q samples to a child `HackRFTransmitter`. Transmissions repeat in FT8's 15-second slots; no large IQ file is stored in a `ConfigMap`.

```yml
apiVersion: radio.frelon.se/v1beta1
kind: FT8Beacon
metadata:
  name: ft8beacon-sample
spec:
  frequency: "144M"
  callsign: "K1ABC"
  gridLocator: "FN42"
  message: CQ
  sampleRate: "2M"
  txGain: "0"
  audioFrequency: 1500
```

`frequency` is the HackRF center frequency and `audioFrequency` is the FT8 audio offset above it. `callsign` and `gridLocator` are required. `message` defaults to `CQ` and can also be `QSO`, `RR73`, or `73`:

- `CQ` transmits `CQ <callsign> <gridLocator>`.
- `QSO` requires `recipientCallsign` and `report`, and transmits `<callsign> <recipientCallsign> <report>`.
- `RR73` and `73` require `recipientCallsign` and transmit `<recipientCallsign> <callsign> RR73` or `<recipientCallsign> <callsign> 73`.

`sampleRate` defaults to 2 MHz (2–20 MHz is supported), `txGain` defaults to 0 dB, and `audioFrequency` defaults to 1500 Hz. Set `FT8BEACON_IMG` to override the default `ft8beacon:dev` modulator image. The beacon owns the child transmitter, stream Service, and modulator Pod, so deleting the beacon cleans them up through Kubernetes garbage collection.

The FT8 modulator uses the in-repo `internal/ft8` package for message encoding, LDPC, tone generation, and waveform synthesis; no external FT8 encoder is required.

## CW beacon

A `CWBeacon` transmits the text in `spec.message` as Morse code. A dedicated modulator Pod generates signed 8-bit I/Q samples and streams them to a child `HackRFTransmitter`; the message is repeated with a word gap between transmissions.

```yml
apiVersion: radio.frelon.se/v1beta1
kind: CWBeacon
metadata:
  name: cwbeacon-sample
spec:
  frequency: "144M"
  message: "CQ K1ABC"
  sampleRate: "2M"
  txGain: "0"
  audioFrequency: 700
  wordsPerMinute: 20
```

`frequency` is the HackRF center frequency and `audioFrequency` is the CW tone offset above it. A zero tone offset produces on-off keying at the center frequency. `sampleRate` defaults to 2 MHz (2–20 MHz is supported), `txGain` defaults to 0 dB, `audioFrequency` defaults to 700 Hz, and `wordsPerMinute` defaults to 20 (1–100 WPM is supported). Letters, digits, spaces, and common Morse punctuation are accepted. Set `CWBEACON_IMG` to override the default `cwbeacon:dev` modulator image.

The beacon owns the child transmitter, stream Service, and modulator Pod. The modulator uses the in-repo `internal/cw` package for Morse encoding, timing, and IQ modulation; no external CW encoder is required.

## SSTV transmitter

An `SSTVTransmitter` decodes a JPEG or PNG image and continuously transmits it using the Martin M1 SSTV mode. A dedicated modulator Pod generates signed 8-bit I/Q samples and streams them to a child `HackRFTransmitter`; the child owns the exclusive DRA claim. The image is read again for each frame, so replacing the file in the mounted volume is picked up on a subsequent frame.

```yml
apiVersion: radio.frelon.se/v1beta1
kind: SSTVTransmitter
metadata:
  name: sstv-sample
spec:
  frequency: "144M"
  sampleRate: "2M"
  txGain: "0"
  mode: martin-m1
  image:
    persistentVolumeClaim:
      claimName: sstv-images
      path: picture.png
```

`frequency` is the HackRF center frequency, `sampleRate` defaults to 2 MHz (2–20 MHz is supported), and `txGain` defaults to 0 dB. Exactly one of `image.configMap` or `image.persistentVolumeClaim` must be set. The image path must be relative to the volume root. SSTV's standard audio tones are generated as complex baseband offsets from `frequency`; no separate audio-frequency field is required. Set `SSTVTRANSMITTER_IMG` to override the default `sstvtransmitter:dev` modulator image.

The SSTV sample in `config/samples/` is intentionally not included in the default sample kustomization. Create the referenced PVC and image before applying it explicitly. Transmitting on radio frequencies is regulated: you are responsible for authorization, frequency, power, and using a suitable antenna or dummy load.

A sample `Sweep` scans a HackRF One across the FM broadcast band at 100 kHz resolution for
five minutes and prints a CSV spectrum line for every tuned band to the container logs. The
controller claims one HackRF device through DRA, so sweeping holds the radio exclusively.

```yml
apiVersion: radio.frelon.se/v1beta1
kind: Sweep
metadata:
  name: sweep-sample-hackrf
spec:
  device:
    hackrf:
      lnaGain: "32"
      vgaGain: "20"
  range:
    start: "88M"
    stop: "108M"
  binWidth: "100k"
  duration: "5m"
```

The same Sweeps work with an RTL-SDR and claim one RTL-SDR device through DRA instead. `binWidth`
is the only knob controlling resolution: `rtl_power` receives the requested bin directly, while
`hackrf_sweep` derives its FFT grouping from it.

```yml
apiVersion: radio.frelon.se/v1beta1
kind: Sweep
metadata:
  name: sweep-sample-rtlsdr
spec:
  device:
    rtlSdr:
      version: v4
      gain: "20"
  range:
    start: "88M"
    stop: "108M"
  binWidth: "125k"
```

Exactly one of `hackrf` or `rtlSdr` must be set. `range.start` must be less than `range.stop`;
HackRF sweeps are capped at 7.25 GHz and snap to whole MHz (the start down, the stop up),
RTL-SDR sweeps must stay within 24 MHz–1766 MHz. `binWidth` defaults to 100 kHz and must sit
between 2445 Hz and 2.8 MHz. When `duration` is set the Pod stops after that time and the
Sweep reports `Completed`; when omitted the sweep continues until the object is deleted.
A validating webhook enforces these rules at admission time. Set `HACKRF_IMG` / `RTLSDR_IMG`
to override the default `hackrf:dev` / `rtl-sdr:dev` sweeping images.

The controller watches the sweep output and publishes the signals it finds to the status:

```sh
kubectl get sweep sweep-sample-hackrf
NAME                  STATE      RANGE                       SIGNALS
sweep-sample-hackrf   Running    {"start":"88M","stop":"108M"}   4
```

Adjacent sweep bins above `detection.threshold` (default -40 dB) merge into one signal with
its center frequency, bandwidth and peak. The strongest `detection.maxSignals` (default 16)
are kept, and `lastSweepTime` shows how fresh the reading is:

```sh
kubectl get sweep sweep-sample-hackrf -o jsonpath='{range .status.signals[*]}{.center}{"\t"}{.bandwidth}{"\t"}{.peak}{"\n"}{end}'
```

The signal list builds up as the sweep streams, resets when the sweep Pod is recreated, and
stays on the Sweep after a finite sweep completes. Thresholds are in the uncalibrated dB of
the receiver, so they are only comparable within one device and gain setting.

Both tools write rows as `date, time, hz_low, hz_high, hz_bin_width, num_samples, dB, dB, ...`,
so a sweep can be captured straight from the Pod logs:

```sh
kubectl logs -f sweep-sample-hackrf > sweep.csv
```

`hackrf_sweep` timestamps include fractional seconds. [heatmap](https://github.com/keenerd/rtl-sdr-misc/blob/master/heatmap/heatmap.py)
only parses whole seconds, so strip them before plotting a waterfall and pick a `--db` ceiling
above the strongest signal:

```sh
sed -E 's/( [0-9]{2}:[0-9]{2}:[0-9]{2})\.[0-9]+,/\1,/' sweep.csv | \
    ./heatmap.py --db -85 -15 --palette twente /dev/stdin waterfall.png
```

**Deploy the Manager to the cluster with the image specified by `IMG`:**

```sh
make deploy IMG=<some-registry>/k8s-radio:tag
```

> **NOTE**: If you encounter RBAC errors, you may need to grant yourself cluster-admin
privileges or be logged in as admin.

**Create instances of your solution**
You can apply the samples (examples) from the config/sample:

```sh
kubectl apply -k config/samples/
```

>**NOTE**: Ensure that the samples has default values to test it out.

### To Uninstall
**Delete the instances (CRs) from the cluster:**

```sh
kubectl delete -k config/samples/
```

**Delete the APIs(CRDs) from the cluster:**

```sh
make uninstall
```

**UnDeploy the controller from the cluster:**

```sh
make undeploy
```

## Project Distribution

Following the options to release and provide this solution to the users.

### By providing a bundle with all YAML files

1. Build the installer for the image built and published in the registry:

```sh
make build-installer IMG=<some-registry>/k8s-radio:tag
```

**NOTE:** The makefile target mentioned above generates an 'install.yaml'
file in the dist directory. This file contains all the resources built
with Kustomize, which are necessary to install this project without its
dependencies.

2. Using the installer

Users can just run 'kubectl apply -f <URL for YAML BUNDLE>' to install
the project, i.e.:

```sh
kubectl apply -f https://raw.githubusercontent.com/<org>/k8s-radio/<tag or branch>/dist/install.yaml
```

### By providing a Helm Chart

1. Build the chart using the optional helm plugin

```sh
kubebuilder edit --plugins=helm/v2-alpha
```

2. See that a chart was generated under 'dist/chart', and users
can obtain this solution from there.

**NOTE:** If you change the project, you need to update the Helm Chart
using the same command above to sync the latest changes. Furthermore,
if you create webhooks, you need to use the above command with
the '--force' flag and manually ensure that any custom configuration
previously added to 'dist/chart/values.yaml' or 'dist/chart/manager/manager.yaml'
is manually re-applied afterwards.

## Contributing
// TODO(user): Add detailed information on how you would like others to contribute to this project

**NOTE:** Run `make help` for more information on all potential `make` targets

More information can be found via the [Kubebuilder Documentation](https://book.kubebuilder.io/introduction.html)

## License
