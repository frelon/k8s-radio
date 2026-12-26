package controller

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	ref "k8s.io/client-go/tools/reference"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	radiov1beta1 "github.com/frelon/k8s-radio/api/v1beta1"
	"github.com/frelon/k8s-radio/internal/cw"
)

const (
	cwBeaconDefaultImage           = "cwbeacon:dev"
	cwBeaconDefaultSampleRate      = int64(2_000_000)
	cwBeaconDefaultTxGain          = int64(0)
	cwBeaconDefaultAudioFrequency  = int32(cw.DefaultAudioFrequency)
	cwBeaconDefaultWordsPerMinute  = int32(cw.DefaultWordsPerMinute)
	cwBeaconStreamPort             = int32(1234)
	cwBeaconModulatorSuffix        = "-modulator"
	cwBeaconConfigAnnotation       = "cwbeacon.frelon.se/config-hash"
	cwBeaconRequeueAfter           = 5 * time.Second
	cwBeaconRecreateAfter          = time.Second
	cwFrequencyFlag                = "--frequency"
	cwSampleRateFlag               = "--sample-rate"
	cwPortFlag                     = "--port"
	cwBeaconResourcesPendingReason = "ResourcesPending"
	cwBeaconRunningReason          = "BeaconRunning"
)

// CWBeaconReconciler reconciles a CWBeacon object.
type CWBeaconReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	// Image is the image used by the CW modulator Pod.
	Image string
}

// +kubebuilder:rbac:groups=radio.frelon.se,resources=cwbeacons,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=radio.frelon.se,resources=cwbeacons/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=radio.frelon.se,resources=cwbeacons/finalizers,verbs=update
// +kubebuilder:rbac:groups=radio.frelon.se,resources=hackrftransmitters,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=radio.frelon.se,resources=hackrftransmitters/status,verbs=get
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update;patch;delete

type cwBeaconConfig struct {
	message        string
	sampleRate     int64
	txGain         int64
	audioFrequency int32
	wordsPerMinute int32
}

// Reconcile creates the child transmitter, its stream Service, and the Pod
// that modulates the configured message and streams IQ samples to it.
func (r *CWBeaconReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	beacon := &radiov1beta1.CWBeacon{}
	if err := r.Get(ctx, req.NamespacedName, beacon); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to get CWBeacon: %w", err)
	}

	config, err := configForCWBeacon(beacon.Spec)
	if err != nil {
		return ctrl.Result{}, err
	}

	transmitter, err := r.ensureTransmitter(ctx, beacon, config)
	if err != nil {
		return ctrl.Result{}, err
	}
	recreateTransmitter, err := r.ensureTransmitterPod(ctx, transmitter, config)
	if err != nil {
		return ctrl.Result{}, err
	}
	if recreateTransmitter {
		return ctrl.Result{RequeueAfter: cwBeaconRecreateAfter}, nil
	}

	service, err := r.ensureStreamService(ctx, beacon)
	if err != nil {
		return ctrl.Result{}, err
	}

	modulator, recreate, err := r.ensureModulator(ctx, beacon, service, config)
	if err != nil {
		return ctrl.Result{}, err
	}
	if recreate {
		return ctrl.Result{RequeueAfter: cwBeaconRecreateAfter}, nil
	}

	if err := r.updateStatus(ctx, beacon, transmitter, modulator); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: cwBeaconRequeueAfter}, nil
}

func configForCWBeacon(spec radiov1beta1.CWBeaconSpec) (cwBeaconConfig, error) {
	if spec.Frequency.Sign() <= 0 {
		return cwBeaconConfig{}, fmt.Errorf("frequency must be greater than zero")
	}
	if strings.TrimSpace(spec.Message) == "" {
		return cwBeaconConfig{}, fmt.Errorf("message must not be empty")
	}

	sampleRate := cwBeaconDefaultSampleRate
	if spec.SampleRate != nil {
		sampleRate = spec.SampleRate.Value()
	}
	if sampleRate < 2_000_000 || sampleRate > 20_000_000 {
		return cwBeaconConfig{}, fmt.Errorf("sampleRate must be between 2000000 and 20000000 Hz")
	}

	txGain := cwBeaconDefaultTxGain
	if spec.TxGain != nil {
		txGain = spec.TxGain.Value()
	}
	if txGain < 0 || txGain > 47 {
		return cwBeaconConfig{}, fmt.Errorf("txGain must be between 0 and 47 dB")
	}

	audioFrequency := cwBeaconDefaultAudioFrequency
	if spec.AudioFrequency != nil {
		audioFrequency = *spec.AudioFrequency
	}
	if !cw.ValidAudioFrequency(sampleRate, int64(audioFrequency)) {
		return cwBeaconConfig{}, fmt.Errorf("audioFrequency must be non-negative and below half the sample rate")
	}

	wordsPerMinute := cwBeaconDefaultWordsPerMinute
	if spec.WordsPerMinute != nil {
		wordsPerMinute = *spec.WordsPerMinute
	}
	if wordsPerMinute < 1 || wordsPerMinute > 100 {
		return cwBeaconConfig{}, fmt.Errorf("wordsPerMinute must be between 1 and 100")
	}
	if _, err := cw.Encode(spec.Message, int(wordsPerMinute)); err != nil {
		return cwBeaconConfig{}, fmt.Errorf("invalid message: %w", err)
	}

	return cwBeaconConfig{
		message:        strings.TrimSpace(spec.Message),
		sampleRate:     sampleRate,
		txGain:         txGain,
		audioFrequency: audioFrequency,
		wordsPerMinute: wordsPerMinute,
	}, nil
}

func (r *CWBeaconReconciler) ensureTransmitter(ctx context.Context, beacon *radiov1beta1.CWBeacon, config cwBeaconConfig) (*radiov1beta1.HackRFTransmitter, error) {
	transmitter := &radiov1beta1.HackRFTransmitter{
		Name: beacon.Name, Namespace: beacon.Namespace,
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, transmitter, func() error {
		if transmitter.UID != "" && !metav1.IsControlledBy(transmitter, beacon) {
			return fmt.Errorf("HackRFTransmitter %q is controlled by another object", transmitter.Name)
		}
		transmitter.Labels = beaconLabels(beacon.Name, hackRFTransmitterName)
		transmitter.Spec = radiov1beta1.HackRFTransmitterSpec{
			Frequency:  beacon.Spec.Frequency,
			SampleRate: resource.NewQuantity(config.sampleRate, resource.DecimalSI),
			TxGain:     resource.NewQuantity(config.txGain, resource.DecimalSI),
			Source: radiov1beta1.HackRFTransmitterSource{
				Stream: &radiov1beta1.StreamSource{
					ContainerPort: &corev1.ContainerPort{
						ContainerPort: cwBeaconStreamPort,
						Protocol:      corev1.ProtocolTCP,
					},
				},
			},
		}
		return controllerutil.SetControllerReference(beacon, transmitter, r.Scheme)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to reconcile HackRFTransmitter: %w", err)
	}
	return transmitter, nil
}

// ensureTransmitterPod replaces a transmitter Pod when its immutable command
// no longer matches the child spec. The HackRFTransmitter controller recreates
// the Pod on its next reconciliation.
func (r *CWBeaconReconciler) ensureTransmitterPod(ctx context.Context, transmitter *radiov1beta1.HackRFTransmitter, config cwBeaconConfig) (bool, error) {
	pod := &corev1.Pod{}
	key := client.ObjectKey{Name: transmitter.Name, Namespace: transmitter.Namespace}
	if err := r.Get(ctx, key, pod); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("failed to get transmitter Pod: %w", err)
	}
	if !metav1.IsControlledBy(pod, transmitter) {
		return false, fmt.Errorf("transmitter Pod %q is controlled by another object", pod.Name)
	}

	desiredArgs := []string{
		cwFrequencyFlag, strconv.FormatInt(transmitter.Spec.Frequency.Value(), 10),
		cwSampleRateFlag, strconv.FormatInt(config.sampleRate, 10),
		txGainFlag, strconv.FormatInt(config.txGain, 10),
		cwPortFlag, strconv.FormatInt(int64(cwBeaconStreamPort), 10),
	}
	stale := pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded ||
		len(pod.Spec.Containers) != 1 ||
		!apiequality.Semantic.DeepEqual(pod.Spec.Containers[0].Args, desiredArgs)
	if !stale {
		return false, nil
	}

	log.FromContext(ctx).Info("Recreating transmitter Pod", "pod", pod.Name)
	if err := r.Delete(ctx, pod); err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("failed to delete stale transmitter Pod: %w", err)
	}
	return true, nil
}

func (r *CWBeaconReconciler) ensureStreamService(ctx context.Context, beacon *radiov1beta1.CWBeacon) (*corev1.Service, error) {
	service := &corev1.Service{
		Name: beacon.Name, Namespace: beacon.Namespace,
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, service, func() error {
		if service.UID != "" && !metav1.IsControlledBy(service, beacon) {
			return fmt.Errorf("service %q is controlled by another object", service.Name)
		}
		service.Labels = beaconLabels(beacon.Name, "cwbeacon-stream")
		service.Spec.Selector = map[string]string{
			nameLabelKey:     hackRFTransmitterName,
			instanceLabelKey: beacon.Name,
		}
		service.Spec.Ports = []corev1.ServicePort{
			{
				Name:       "iq",
				Port:       cwBeaconStreamPort,
				TargetPort: intstr.FromInt32(cwBeaconStreamPort),
				Protocol:   corev1.ProtocolTCP,
			},
		}
		return controllerutil.SetControllerReference(beacon, service, r.Scheme)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to reconcile stream Service: %w", err)
	}
	return service, nil
}

func (r *CWBeaconReconciler) ensureModulator(ctx context.Context, beacon *radiov1beta1.CWBeacon, service *corev1.Service, config cwBeaconConfig) (*corev1.Pod, bool, error) {
	desired, err := r.modulatorPod(beacon, service, config)
	if err != nil {
		return nil, false, fmt.Errorf("failed to build modulator Pod: %w", err)
	}
	existing := &corev1.Pod{}
	key := client.ObjectKeyFromObject(desired)
	if err := r.Get(ctx, key, existing); err != nil {
		if !apierrors.IsNotFound(err) {
			return nil, false, fmt.Errorf("failed to get modulator Pod: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil {
			return nil, false, fmt.Errorf("failed to create modulator Pod: %w", err)
		}
		return desired, false, nil
	}

	if !metav1.IsControlledBy(existing, beacon) {
		return nil, false, fmt.Errorf("modulator Pod %q is controlled by another object", existing.Name)
	}
	if existing.Annotations[cwBeaconConfigAnnotation] != desired.Annotations[cwBeaconConfigAnnotation] {
		log.FromContext(ctx).Info("Recreating modulator Pod after configuration change", "pod", existing.Name)
		if err := r.Delete(ctx, existing); err != nil && !apierrors.IsNotFound(err) {
			return nil, false, fmt.Errorf("failed to delete outdated modulator Pod: %w", err)
		}
		return nil, true, nil
	}
	if existing.Status.Phase == corev1.PodSucceeded || existing.Status.Phase == corev1.PodFailed {
		if err := r.Delete(ctx, existing); err != nil && !apierrors.IsNotFound(err) {
			return nil, false, fmt.Errorf("failed to delete completed modulator Pod: %w", err)
		}
		return nil, true, nil
	}
	return existing, false, nil
}

func (r *CWBeaconReconciler) modulatorPod(beacon *radiov1beta1.CWBeacon, service *corev1.Service, config cwBeaconConfig) (*corev1.Pod, error) {
	image := r.Image
	if image == "" {
		image = cwBeaconDefaultImage
	}

	runAsNonRoot := true
	readOnlyRootFilesystem := true
	allowPrivilegeEscalation := false
	automountServiceAccountToken := false
	terminationGracePeriod := int64(10)

	pod := &corev1.Pod{
		Name:      beacon.Name + cwBeaconModulatorSuffix,
		Namespace: beacon.Namespace,
		Labels:    beaconLabels(beacon.Name, "cwbeacon-modulator"),
		Annotations: map[string]string{
			cwBeaconConfigAnnotation: cwModulatorConfigHash(config, image),
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyOnFailure,
			AutomountServiceAccountToken:  &automountServiceAccountToken,
			TerminationGracePeriodSeconds: &terminationGracePeriod,
			Containers: []corev1.Container{
				{
					Name:    "modulator",
					Image:   image,
					Command: []string{"/usr/local/bin/cw-beacon"},
					Args: []string{
						"--message", config.message,
						cwSampleRateFlag, strconv.FormatInt(config.sampleRate, 10),
						"--audio-frequency", strconv.FormatInt(int64(config.audioFrequency), 10),
						"--words-per-minute", strconv.FormatInt(int64(config.wordsPerMinute), 10),
						"--host", service.Name + "." + service.Namespace + ".svc",
						cwPortFlag, strconv.FormatInt(int64(cwBeaconStreamPort), 10),
					},
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("250m"),
							corev1.ResourceMemory: resource.MustParse("128Mi"),
						},
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("2"),
							corev1.ResourceMemory: resource.MustParse("512Mi"),
						},
					},
					SecurityContext: &corev1.SecurityContext{
						RunAsNonRoot:             &runAsNonRoot,
						ReadOnlyRootFilesystem:   &readOnlyRootFilesystem,
						AllowPrivilegeEscalation: &allowPrivilegeEscalation,
						Capabilities: &corev1.Capabilities{
							Drop: []corev1.Capability{dropAllCapability},
						},
					},
				},
			},
		},
	}

	if err := controllerutil.SetControllerReference(beacon, pod, r.Scheme); err != nil {
		return nil, fmt.Errorf("failed to set modulator owner reference: %w", err)
	}
	return pod, nil
}

func cwModulatorConfigHash(config cwBeaconConfig, image string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d\x00%d\x00%d\x00%s", config.message, config.sampleRate, config.audioFrequency, config.wordsPerMinute, config.txGain, image)))
	return fmt.Sprintf("%x", sum)
}

func (r *CWBeaconReconciler) updateStatus(ctx context.Context, beacon *radiov1beta1.CWBeacon, transmitter *radiov1beta1.HackRFTransmitter, modulator *corev1.Pod) error {
	state := radiov1beta1.CWBeaconStateWaiting
	condition := metav1.Condition{
		Type:               radiov1beta1.ReadyCondition,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: beacon.Generation,
		Reason:             cwBeaconResourcesPendingReason,
		Message:            "Waiting for transmitter and modulator Pods to run",
	}

	switch {
	case transmitter.Status.State == radiov1beta1.HackRFTransmitterStateFailed || modulator.Status.Phase == corev1.PodFailed:
		state = radiov1beta1.CWBeaconStateFailed
		condition.Reason = radiov1beta1.PodFailedReason
		condition.Message = "CW beacon transmitter or modulator failed"
	case modulator.Status.Phase == corev1.PodSucceeded:
		state = radiov1beta1.CWBeaconStateFailed
		condition.Reason = radiov1beta1.PodFailedReason
		condition.Message = "Modulator Pod completed unexpectedly"
	case transmitter.Status.State == radiov1beta1.HackRFTransmitterStateRunning && modulator.Status.Phase == corev1.PodRunning:
		state = radiov1beta1.CWBeaconStateRunning
		condition.Status = metav1.ConditionTrue
		condition.Reason = cwBeaconRunningReason
		condition.Message = "CW beacon is transmitting"
	}

	transmitterRef, err := ref.GetReference(r.Scheme, transmitter)
	if err != nil {
		return fmt.Errorf("failed to create transmitter reference: %w", err)
	}
	modulatorRef, err := ref.GetReference(r.Scheme, modulator)
	if err != nil {
		return fmt.Errorf("failed to create modulator reference: %w", err)
	}

	changed := beacon.Status.State != state ||
		!apiequality.Semantic.DeepEqual(beacon.Status.Transmitter, transmitterRef) ||
		!apiequality.Semantic.DeepEqual(beacon.Status.Modulator, modulatorRef)
	conditionChanged := meta.SetStatusCondition(&beacon.Status.Conditions, condition)
	if !changed && !conditionChanged {
		return nil
	}

	beacon.Status.State = state
	beacon.Status.Transmitter = transmitterRef
	beacon.Status.Modulator = modulatorRef
	if err := r.Status().Update(ctx, beacon); err != nil {
		return fmt.Errorf("failed to update CWBeacon status: %w", err)
	}
	return nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *CWBeaconReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&radiov1beta1.CWBeacon{}).
		Owns(&radiov1beta1.HackRFTransmitter{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.Pod{}).
		Named("cwbeacon").
		Complete(r)
}
