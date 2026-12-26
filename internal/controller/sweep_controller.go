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

package controller

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strconv"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	ref "k8s.io/client-go/tools/reference"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
)

const (
	hzPerMHz = int64(1_000_000)

	hackRFSweepTool    = "hackrf_sweep"
	rtlSdrSweepTool    = "rtl_power"
	timeoutTool        = "/usr/bin/timeout"
	stdoutOutputTarget = "-"

	// hackRFSweepDefaultBinWidth matches the 1 MHz bin grouping hackrf_sweep
	// would produce without the -w flag.
	hackRFSweepDefaultBinWidth = int64(1_000_000)

	// Kubernetes label keys and values used on controller-managed Pods.
	nameLabelKey     = "app.kubernetes.io/name"
	instanceLabelKey = "app.kubernetes.io/instance"
	managedByLabel   = "app.kubernetes.io/managed-by"
	managedByValue   = "k8s-radio"

	hackRFTransmitterName = "hackrftransmitter"
	txGainFlag            = "--tx-gain"

	// SweepPodContainerName is the name of the single container in a sweep
	// Pod and the label value identifying sweep Pods.
	SweepPodContainerName = "sweep"

	dropAllCapability = "ALL"

	// defaultSignalFlushInterval is how often detected signals are published
	// to the Sweep status while a sweep streams.
	defaultSignalFlushInterval = 5 * time.Second

	// defaultSweepDetectionThreshold and defaultSweepMaxSignals mirror the
	// API defaults. They are applied when the Sweep object does not carry
	// them, e.g. because no webhook defaulted it.
	defaultSweepDetectionThreshold = -40.0
	defaultSweepMaxSignals         = 16

	// signalBinFreshness is the sweep-time window within which a bin must
	// have met the detection threshold to still count as a signal. It lets
	// transient spikes age out instead of chaining distinct signals into
	// one ever-widening run.
	signalBinFreshness = 30 * time.Second

	// sweepMinBinHits and sweepMinBinDuty keep fluttering noise-floor bins
	// from forming signals: a bin must beat the threshold in at least
	// this many rows and in at least this fraction of the rows that
	// carried it.
	sweepMinBinHits = 3
	sweepMinBinDuty = 0.1
)

// LogStreamer supplies the live stdout of a Sweep Pod.
type LogStreamer interface {
	Stream(ctx context.Context, pod types.NamespacedName) (io.ReadCloser, error)
}

// KubernetesLogStreamer reads Sweep Pod logs through the Kubernetes API.
type KubernetesLogStreamer struct {
	Clientset kubernetes.Interface
}

func (s *KubernetesLogStreamer) Stream(ctx context.Context, pod types.NamespacedName) (io.ReadCloser, error) {
	return s.Clientset.CoreV1().Pods(pod.Namespace).
		GetLogs(pod.Name, &corev1.PodLogOptions{
			Container: SweepPodContainerName,
			Follow:    true,
		}).
		Stream(ctx)
}

// sweepStream tracks one running signal detection stream.
type sweepStream struct {
	cancel context.CancelFunc
	podUID types.UID
}

// SweepReconciler reconciles a Sweep object.
type SweepReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	HackRFImage string
	RtlSdrImage string

	// LogStreamer streams the stdout of Sweep Pods. When it is nil, no
	// signals are detected and the Sweep status stays without signals.
	LogStreamer LogStreamer

	// SignalFlushInterval is how often detected signals are published to
	// the Sweep status. It defaults to five seconds.
	SignalFlushInterval time.Duration

	streamMu sync.Mutex
	streams  map[types.NamespacedName]*sweepStream
	runCtx   context.Context
}

// +kubebuilder:rbac:groups=radio.frelon.se,resources=sweeps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=radio.frelon.se,resources=sweeps/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=radio.frelon.se,resources=sweeps/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods/log,verbs=get

// Reconcile creates and tracks a sweeping Pod for a Sweep.
func (r *SweepReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("name", req.String())

	sweep := &radiov1beta1.Sweep{}
	if err := r.Get(ctx, req.NamespacedName, sweep); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to get Sweep: %w", err)
	}

	pod := &corev1.Pod{}
	if err := r.Get(ctx, req.NamespacedName, pod); err != nil {
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("failed to get sweep Pod: %w", err)
		}

		pod, err = r.podForSweep(sweep)
		if err != nil {
			return ctrl.Result{}, err
		}

		logger.Info("Creating sweep Pod", "pod", pod.Name)
		if err := r.Create(ctx, pod); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to create sweep Pod: %w", err)
		}
	}

	if !metav1.IsControlledBy(pod, sweep) {
		return ctrl.Result{}, fmt.Errorf("sweep Pod %q is not controlled by Sweep", pod.Name)
	}

	if pod.Status.Phase == corev1.PodRunning {
		// Rows stream into the signal detector only while the sweep is
		// producing rows. A stream of a terminated Pod ends at the log
		// end and flushes the remaining bins on its own.
		r.ensureSweepStream(req.NamespacedName, pod)
	}

	if err := r.updateStatus(ctx, sweep, pod); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, nil
}

func (r *SweepReconciler) podForSweep(sweep *radiov1beta1.Sweep) (*corev1.Pod, error) {
	binWidth := defaultBinWidth(sweep)

	var container *corev1.Container

	switch {
	case sweep.Spec.Device.HackRF != nil && sweep.Spec.Device.RtlSdr != nil:
		return nil, fmt.Errorf("exactly one of hackrf or rtlSdr device must be set")
	case sweep.Spec.Device.HackRF != nil:
		container = r.containerForHackRF(sweep, binWidth)
	case sweep.Spec.Device.RtlSdr != nil:
		container = r.containerForRtlSdr(sweep, binWidth)
	default:
		return nil, fmt.Errorf("exactly one of hackrf or rtlSdr device must be set")
	}

	if err := validateFrequencyRange(sweep.Spec.Range); err != nil {
		return nil, err
	}

	pod := &corev1.Pod{
		Spec: corev1.PodSpec{
			// OnFailure lets a crashed sweep Pod restart while a sweep that
			// finished after a finite duration stays Completed.
			RestartPolicy: corev1.RestartPolicyOnFailure,
			Containers:    []corev1.Container{*container},
		},
	}
	pod.Name = sweep.Name
	pod.Namespace = sweep.Namespace
	pod.Labels = map[string]string{
		nameLabelKey:     SweepPodContainerName,
		instanceLabelKey: sweep.Name,
		managedByLabel:   managedByValue,
	}

	if err := controllerutil.SetControllerReference(sweep, pod, r.Scheme); err != nil {
		return nil, fmt.Errorf("failed to set sweep Pod owner reference: %w", err)
	}

	return pod, nil
}

// containerForHackRF builds a container running hackrf_sweep. hackrf_sweep
// prints CSV spectrum lines to stdout, which end up in the container logs.
func (r *SweepReconciler) containerForHackRF(sweep *radiov1beta1.Sweep, binWidth int64) *corev1.Container {
	device := sweep.Spec.Device.HackRF

	lnaGain := int64(32)
	if device.LnaGain != nil {
		lnaGain = device.LnaGain.Value()
	}

	vgaGain := int64(20)
	if device.VgaGain != nil {
		vgaGain = device.VgaGain.Value()
	}

	// hackrf_sweep expects whole MHz and its -f flag parses integers, so the
	// range is snapped: the start down, the stop up.
	startMHz := sweep.Spec.Range.Start.Value() / hzPerMHz
	stopMHz := (sweep.Spec.Range.Stop.Value() + hzPerMHz - 1) / hzPerMHz

	args := []string{
		"-f", strconv.FormatInt(startMHz, 10) + ":" + strconv.FormatInt(stopMHz, 10),
		"-l", strconv.FormatInt(lnaGain, 10),
		"-g", strconv.FormatInt(vgaGain, 10),
		"-w", strconv.FormatInt(binWidth, 10),
	}
	if device.Amp {
		args = append(args, "-a", "1")
	}

	image := r.HackRFImage
	if image == "" {
		image = HackRFDefaultImage
	}

	readOnlyRootFilesystem := true
	allowPrivilegeEscalation := false
	userID := int64(0)

	return &corev1.Container{
		Name:    SweepPodContainerName,
		Image:   image,
		Command: sweepCommand(timeoutTool, hackRFSweepTool, sweep.Spec.Duration),
		Args:    args,
		Resources: corev1.ResourceRequirements{
			Limits: corev1.ResourceList{
				HackRFResourceName: *resource.NewQuantity(1, resource.DecimalSI),
			},
		},
		SecurityContext: &corev1.SecurityContext{
			// USB device nodes are root-owned. UID 0 can use the owner
			// read/write bits without any additional capabilities.
			RunAsUser:                &userID,
			ReadOnlyRootFilesystem:   &readOnlyRootFilesystem,
			AllowPrivilegeEscalation: &allowPrivilegeEscalation,
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{dropAllCapability},
			},
		},
	}
}

// containerForRtlSdr builds a container running rtl_power. A trailing "-"
// makes rtl_power print CSV spectrum lines to stdout, which end up in the
// container logs.
func (r *SweepReconciler) containerForRtlSdr(sweep *radiov1beta1.Sweep, binWidth int64) *corev1.Container {
	device := sweep.Spec.Device.RtlSdr

	startHz := sweep.Spec.Range.Start.Value()
	stopHz := sweep.Spec.Range.Stop.Value()

	args := []string{
		"-f", fmt.Sprintf("%d:%d:%d", startHz, stopHz, binWidth),
	}
	if sweep.Spec.Duration != nil {
		args = append(args, "-e", strconv.FormatInt(durationSeconds(sweep.Spec.Duration), 10))
	}
	if device.Gain != nil {
		args = append(args, "-g", strconv.FormatInt(device.Gain.Value(), 10))
	}
	args = append(args, stdoutOutputTarget)

	image := r.RtlSdrImage
	if image == "" {
		image = RtlSdrDefaultImage
	}

	readOnlyRootFilesystem := true
	runAsNonRoot := true
	userID := int64(65532)

	return &corev1.Container{
		Name:    SweepPodContainerName,
		Image:   image,
		Command: []string{"/bin/" + rtlSdrSweepTool},
		Args:    args,
		Resources: corev1.ResourceRequirements{
			Limits: corev1.ResourceList{
				RtlSdrResourceName: *resource.NewQuantity(1, resource.DecimalSI),
			},
		},
		SecurityContext: &corev1.SecurityContext{
			RunAsNonRoot:           &runAsNonRoot,
			ReadOnlyRootFilesystem: &readOnlyRootFilesystem,
			RunAsUser:              &userID,
		},
	}
}

// sweepCommand wraps the tool in timeout when a finite duration is set. The
// tools handle SIGTERM gracefully, so a timed out sweep exits successfully.
// --preserve-status makes timeout report the tool's own exit code instead of
// the 124 it returns by default when it had to signal the command.
func sweepCommand(timeout, tool string, duration *metav1.Duration) []string {
	if duration == nil {
		return []string{tool}
	}

	return []string{
		timeout,
		"--preserve-status",
		strconv.FormatInt(durationSeconds(duration), 10) + "s",
		tool,
	}
}

// durationSeconds returns the duration in whole seconds, rounded away from
// zero so sub-second durations still produce a positive timeout.
func durationSeconds(duration *metav1.Duration) int64 {
	seconds := int64(duration.Seconds())
	if seconds < 1 {
		return 1
	}

	return seconds
}

func defaultBinWidth(sweep *radiov1beta1.Sweep) int64 {
	if sweep.Spec.BinWidth != nil {
		return sweep.Spec.BinWidth.Value()
	}

	return hackRFSweepDefaultBinWidth
}

func validateFrequencyRange(rng radiov1beta1.FrequencyRange) error {
	if rng.Start.Sign() <= 0 {
		return fmt.Errorf("range start must be greater than zero")
	}

	if rng.Start.Value() >= rng.Stop.Value() {
		return fmt.Errorf("range start must be less than range stop")
	}

	return nil
}

func (r *SweepReconciler) updateStatus(ctx context.Context, sweep *radiov1beta1.Sweep, pod *corev1.Pod) error {
	logger := log.FromContext(ctx)

	state := radiov1beta1.SweepStateWaiting
	condition := metav1.Condition{
		Type:               radiov1beta1.ReadyCondition,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: sweep.Generation,
		Reason:             hackRFPodPendingReason,
		Message:            "Waiting for sweep Pod to run",
	}

	switch pod.Status.Phase {
	case corev1.PodRunning:
		state = radiov1beta1.SweepStateRunning
		condition.Status = metav1.ConditionTrue
		condition.Reason = hackRFPodRunningReason
		condition.Message = "Sweep Pod is running"
	case corev1.PodSucceeded:
		if sweep.Spec.Duration != nil {
			// The sweep ran for its configured duration and finished.
			state = radiov1beta1.SweepStateCompleted
			condition.Reason = "SweepComplete"
			condition.Message = "Sweep completed"
		} else {
			state = radiov1beta1.SweepStateFailed
			condition.Reason = radiov1beta1.PodFailedReason
			condition.Message = "Sweep Pod completed unexpectedly"
		}
	case corev1.PodFailed:
		state = radiov1beta1.SweepStateFailed
		condition.Reason = radiov1beta1.PodFailedReason
		condition.Message = "Sweep Pod failed"
	}

	podRef, err := ref.GetReference(r.Scheme, pod)
	if err != nil {
		return fmt.Errorf("failed to create sweep Pod reference: %w", err)
	}

	changed := sweep.Status.State != state || !apiequality.Semantic.DeepEqual(sweep.Status.Pod, podRef)
	conditionChanged := meta.SetStatusCondition(&sweep.Status.Conditions, condition)
	if !changed && !conditionChanged {
		return nil
	}

	sweep.Status.State = state
	sweep.Status.Pod = podRef
	if err := r.updateSweepStatus(ctx, sweep); err != nil {
		return err
	}

	logger.Info("Updated Sweep status", "state", state)
	return nil
}

// updateSweepStatus writes the prepared status of a Sweep, retrying once
// per conflict from concurrent writers such as the signal stream's status
// flushes.
func (r *SweepReconciler) updateSweepStatus(ctx context.Context, sweep *radiov1beta1.Sweep) error {
	for attempt := 0; ; attempt++ {
		err := r.Status().Update(ctx, sweep)
		if err == nil {
			return nil
		}

		if !apierrors.IsConflict(err) || attempt >= 2 {
			return fmt.Errorf("failed to update Sweep status: %w", err)
		}

		// Re-read the latest status and reapply the values computed before.
		fresh := &radiov1beta1.Sweep{}
		if err := r.Get(ctx, client.ObjectKeyFromObject(sweep), fresh); err != nil {
			return fmt.Errorf("failed to re-read Sweep after status conflict: %w", err)
		}

		fresh.Status.State = sweep.Status.State
		fresh.Status.Pod = sweep.Status.Pod.DeepCopy()
		// The list is a listMapKey=map keyed by condition type; merge by
		// type instead of replacing so no duplicates are written.
		for _, condition := range sweep.Status.Conditions {
			meta.SetStatusCondition(&fresh.Status.Conditions, condition)
		}
		sweep = fresh
	}
}

// SetupWithManager sets up the controller with the Manager.
func (r *SweepReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := mgr.Add(r); err != nil {
		return fmt.Errorf("failed to add Sweep signal streamer: %w", err)
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&radiov1beta1.Sweep{}).
		Owns(&corev1.Pod{}).
		Named(SweepPodContainerName).
		Complete(r)
}

// Start implements manager.Runnable. It stops all signal detection streams
// when the manager stops.
func (r *SweepReconciler) Start(ctx context.Context) error {
	r.streamMu.Lock()
	r.runCtx = ctx
	r.streamMu.Unlock()

	<-ctx.Done()

	logger := log.FromContext(ctx)
	logger.Info("Stopping sweep signal detection streams")

	r.streamMu.Lock()
	defer r.streamMu.Unlock()
	for key, stream := range r.streams {
		stream.cancel()
		delete(r.streams, key)
	}
	return nil
}

// ensureSweepStream starts a signal detection stream for a running sweep
// Pod, replacing any stream that tracks a previous incarnation of the Pod.
func (r *SweepReconciler) ensureSweepStream(key types.NamespacedName, pod *corev1.Pod) {
	if r.LogStreamer == nil {
		return
	}

	r.streamMu.Lock()
	defer r.streamMu.Unlock()

	if r.streams == nil {
		r.streams = map[types.NamespacedName]*sweepStream{}
	}

	if existing := r.streams[key]; existing != nil {
		if existing.podUID == pod.UID {
			return
		}
		existing.cancel()
	}

	base := r.runCtx
	if base == nil {
		base = context.Background()
	}

	ctx, cancel := context.WithCancel(base)
	r.streams[key] = &sweepStream{cancel: cancel, podUID: pod.UID}

	go r.streamSweepSignals(ctx, key, pod.UID)
}

func (r *SweepReconciler) removeSweepStream(key types.NamespacedName, podUID types.UID) {
	r.streamMu.Lock()
	defer r.streamMu.Unlock()

	if stream := r.streams[key]; stream != nil && stream.podUID == podUID {
		stream.cancel()
		delete(r.streams, key)
	}
}

// streamSweepSignals follows the stdout of a sweep Pod, accumulates the
// per-bin peaks of every sweep row and periodically publishes the detected
// signals to the Sweep status. It ends with a final flush when the log
// ends, which is when the Pod terminates.
func (r *SweepReconciler) streamSweepSignals(ctx context.Context, key types.NamespacedName, podUID types.UID) {
	logger := log.FromContext(ctx).WithValues("sweep", key.String(), "pod", key.Name)

	reader, err := r.LogStreamer.Stream(ctx, key)
	if err != nil {
		if ctx.Err() == nil {
			logger.Error(err, "Failed to open sweep log stream")
		}
		r.removeSweepStream(key, podUID)
		return
	}
	defer func() {
		_ = reader.Close()
	}()

	interval := r.SignalFlushInterval
	if interval <= 0 {
		interval = defaultSignalFlushInterval
	}

	// The detection settings apply for the lifetime of the stream; they
	// take effect again once the Sweep Pod is recreated.
	threshold, maxSignals := defaultSweepDetectionThreshold, defaultSweepMaxSignals
	sweep := &radiov1beta1.Sweep{}
	if err := r.Get(ctx, key, sweep); err == nil {
		threshold, maxSignals = sweepDetection(sweep)
	}

	acc := newSweepAccumulator(threshold)
	var publishedSignals []radiov1beta1.Signal
	var publishedTime time.Time

	flush := func() {
		sweep := &radiov1beta1.Sweep{}
		if err := r.Get(ctx, key, sweep); err != nil {
			// A deleted Sweep takes its Pod along; the stream ends.
			return
		}

		signals := signalsToAPI(acc.signals(maxSignals))
		rowTime := acc.lastRowTime()

		if apiequality.Semantic.DeepEqual(signals, publishedSignals) && rowTime.Equal(publishedTime) {
			return
		}

		updated := sweep.DeepCopy()
		updated.Status.Signals = signals
		updated.Status.SignalCount = int32(len(signals))
		if !rowTime.IsZero() {
			updated.Status.LastSweepTime = &metav1.Time{Time: rowTime}
		} else {
			updated.Status.LastSweepTime = nil
		}

		if err := r.Status().Patch(ctx, updated, client.MergeFrom(sweep)); err != nil {
			if apierrors.IsNotFound(err) {
				return
			}
			logger.Error(err, "Failed to publish detected sweep signals")
			return
		}

		publishedSignals = signals
		publishedTime = rowTime
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	for scanner.Scan() {
		if row, err := parseSweepRow(scanner.Text()); err == nil {
			acc.addRow(row)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			flush()
		default:
		}
	}

	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		logger.Info("Sweep log stream failed", "error", err)
	}

	// The log ended, which is when the sweep Pod terminated. Publish the
	// accumulated signals a final time.
	flush()
	r.removeSweepStream(key, podUID)
}

// sweepDetection returns the detection threshold and signal cap configured
// on a Sweep, substituting the defaults for unset values.
func sweepDetection(sweep *radiov1beta1.Sweep) (float64, int) {
	threshold := defaultSweepDetectionThreshold
	maxSignals := defaultSweepMaxSignals

	if sweep.Spec.Detection != nil {
		if sweep.Spec.Detection.Threshold != nil {
			threshold = *sweep.Spec.Detection.Threshold
		}
		if sweep.Spec.Detection.MaxSignals != nil && *sweep.Spec.Detection.MaxSignals > 0 {
			maxSignals = int(*sweep.Spec.Detection.MaxSignals)
		}
	}

	return threshold, maxSignals
}

func signalsToAPI(detected []detectedSignal) []radiov1beta1.Signal {
	if detected == nil {
		return nil
	}

	signals := make([]radiov1beta1.Signal, 0, len(detected))
	for _, signal := range detected {
		peakFrequency := resource.NewQuantity(signal.peakFreq, resource.DecimalSI)
		apiSignal := radiov1beta1.Signal{
			Center:        *resource.NewQuantity(signal.center, resource.DecimalSI),
			Bandwidth:     *resource.NewQuantity(signal.bandwidth, resource.DecimalSI),
			Peak:          signal.peak,
			PeakFrequency: peakFrequency,
			FirstSeenAt:   metav1.Time{Time: signal.first},
			LastSeenAt:    metav1.Time{Time: signal.last},
		}
		signals = append(signals, apiSignal)
	}

	return signals
}
