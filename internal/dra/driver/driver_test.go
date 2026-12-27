package driver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/frelon/k8s-radio/device-plugin/usb"
	draapi "github.com/frelon/k8s-radio/internal/dra"
	resourcev1 "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/dynamic-resource-allocation/kubeletplugin"
	"tags.cncf.io/container-device-interface/pkg/cdi"
	specs "tags.cncf.io/container-device-interface/specs-go"
)

func TestRefreshDevicesPublishesCapabilities(t *testing.T) {
	d := newTestDriver(t, "")
	if err := d.refreshDevices(); err != nil {
		t.Fatal(err)
	}
	resources := d.driverResourcesLocked()
	pool := resources.Pools["node-a"]
	if len(pool.Slices) != 1 || len(pool.Slices[0].Devices) != 2 {
		t.Fatalf("unexpected resources: %#v", resources)
	}

	devices := map[string]resourcev1.Device{}
	for _, device := range pool.Slices[0].Devices {
		devices[device.Name] = device
	}
	hackRF := devices[hackRFTestName()]
	if hackRF.Attributes[draapi.TypeAttribute].StringValue == nil ||
		*hackRF.Attributes[draapi.TypeAttribute].StringValue != "hackrf" {
		t.Fatalf("HackRF attributes = %#v", hackRF.Attributes)
	}
	if got := *hackRF.Attributes[draapi.MaxFrequencyAttr].IntValue; got != 6_000_000_000 {
		t.Fatalf("HackRF max frequency = %d", got)
	}
	if got := *hackRF.Attributes[draapi.MaxSweepFrequencyAttr].IntValue; got != 7_250_000_000 {
		t.Fatalf("HackRF max sweep frequency = %d", got)
	}
	rtl := devices[rtlSdrTestName()]
	if got := *rtl.Attributes[draapi.MinFrequencyAttr].IntValue; got != 24_000_000 {
		t.Fatalf("RTL-SDR min frequency = %d", got)
	}
	if *rtl.Attributes[draapi.TxCapableAttr].BoolValue {
		t.Fatal("RTL-SDR must not advertise transmit capability")
	}
}

func TestPrepareIsExclusiveAndUnprepareReleasesDevice(t *testing.T) {
	d := newTestDriver(t, "")
	if err := d.refreshDevices(); err != nil {
		t.Fatal(err)
	}
	deviceName := hackRFTestName()
	claim := testClaim("claim-1", deviceName)

	results, err := d.PrepareResourceClaims(t.Context(), []*resourcev1.ResourceClaim{claim})
	if err != nil {
		t.Fatal(err)
	}
	if results[claim.UID].Err != nil {
		t.Fatal(results[claim.UID].Err)
	}
	if len(results[claim.UID].Devices) != 1 {
		t.Fatalf("prepared devices = %#v", results[claim.UID].Devices)
	}
	prepared := results[claim.UID].Devices[0]
	if len(prepared.CDIDeviceIDs) != 1 || prepared.Metadata == nil {
		t.Fatalf("unexpected preparation result: %#v", prepared)
	}
	if got := *prepared.Metadata.Attributes[draapi.TypeAttribute].StringValue; got != "hackrf" {
		t.Fatalf("metadata type = %q", got)
	}

	cdiFile := d.prepared[claim.UID].Devices[0].CDIFile
	data, err := os.ReadFile(cdiFile)
	if err != nil {
		t.Fatal(err)
	}
	var spec specs.Spec
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	if _, err := cdi.ReadSpec(cdiFile, 0); err != nil {
		t.Fatalf("generated CDI spec is invalid: %v", err)
	}
	if spec.Kind != "radio.frelon.se/radio" || spec.Version != "0.5.0" {
		t.Fatalf("unexpected CDI identity: kind=%q version=%q", spec.Kind, spec.Version)
	}
	if len(spec.Devices) != 1 || len(spec.Devices[0].ContainerEdits.DeviceNodes) != 1 {
		t.Fatalf("unexpected CDI spec: %#v", spec)
	}
	node := spec.Devices[0].ContainerEdits.DeviceNodes[0]
	if node.Path != "/dev/bus/usb/001/002" || node.Permissions != "rw" {
		t.Fatalf("unexpected CDI device node: %#v", node)
	}

	// Repeating preparation is idempotent and does not change the CDI ID.
	again, err := d.PrepareResourceClaims(t.Context(), []*resourcev1.ResourceClaim{claim})
	if err != nil || again[claim.UID].Err != nil {
		t.Fatalf("repeated preparation failed: %v, %v", err, again[claim.UID].Err)
	}
	if again[claim.UID].Devices[0].CDIDeviceIDs[0] != prepared.CDIDeviceIDs[0] {
		t.Fatal("CDI ID changed on repeated preparation")
	}

	other := testClaim("claim-2", deviceName)
	otherResults, err := d.PrepareResourceClaims(t.Context(), []*resourcev1.ResourceClaim{other})
	if err != nil {
		t.Fatal(err)
	}
	if otherResults[other.UID].Err == nil {
		t.Fatal("expected a second claim to be rejected while the device is prepared")
	}

	_, err = d.UnprepareResourceClaims(t.Context(), []kubeletplugin.NamespacedObject{{
		Namespace: claim.Namespace, Name: claim.Name,
		UID: claim.UID,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cdiFile); !os.IsNotExist(err) {
		t.Fatalf("CDI file still exists: %v", err)
	}

	otherResults, err = d.PrepareResourceClaims(t.Context(), []*resourcev1.ResourceClaim{other})
	if err != nil || otherResults[other.UID].Err != nil {
		t.Fatalf("device was not released: %v, %v", err, otherResults[other.UID].Err)
	}
}

func TestPreparedStateSurvivesDriverRestart(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "prepared.json")
	d := newTestDriver(t, statePath)
	if err := d.refreshDevices(); err != nil {
		t.Fatal(err)
	}
	claim := testClaim("claim-restart", hackRFTestName())
	results, err := d.PrepareResourceClaims(t.Context(), []*resourcev1.ResourceClaim{claim})
	if err != nil || results[claim.UID].Err != nil {
		t.Fatalf("prepare failed: %v, %v", err, results[claim.UID].Err)
	}

	restarted := newTestDriver(t, statePath)
	if err := restarted.refreshDevices(); err != nil {
		t.Fatal(err)
	}
	cdiFile := restarted.prepared[claim.UID].Devices[0].CDIFile
	if err := os.Remove(cdiFile); err != nil {
		t.Fatal(err)
	}
	results, err = restarted.PrepareResourceClaims(t.Context(), []*resourcev1.ResourceClaim{claim})
	if err != nil || results[claim.UID].Err != nil {
		t.Fatalf("prepare after restart failed: %v, %v", err, results[claim.UID].Err)
	}
	if len(results[claim.UID].Devices) != 1 {
		t.Fatalf("state was not restored: %#v", results[claim.UID])
	}
	if _, err := os.Stat(cdiFile); err != nil {
		t.Fatalf("CDI file was not restored: %v", err)
	}
}

func TestStringAttributeHashesLongValues(t *testing.T) {
	attribute := stringAttribute(strings.Repeat("x", 65))
	if attribute.StringValue == nil || len(*attribute.StringValue) != 64 {
		t.Fatalf("long attribute was not bounded: %#v", attribute)
	}
}

func TestDeviceNamePreservesSafeSerial(t *testing.T) {
	if got := deviceName(&usb.Device{Serial: "abc-123"}, draapi.DeviceTypeHackRF); got != "hackrf-abc-123" {
		t.Fatalf("safe serial name = %q", got)
	}
}

func TestDeviceNameDistinguishesSanitizationCollisions(t *testing.T) {
	underscore := deviceName(&usb.Device{Serial: "a_b"}, draapi.DeviceTypeHackRF)
	dash := deviceName(&usb.Device{Serial: "a-b"}, draapi.DeviceTypeHackRF)
	if underscore == dash {
		t.Fatalf("distinct serials produced the same name %q", underscore)
	}
}

func TestDeviceNameStableAcrossUSBReenumeration(t *testing.T) {
	first := deviceName(&usb.Device{Serial: "stable-serial", Bus: 1, Dev: 2}, draapi.DeviceTypeHackRF)
	second := deviceName(&usb.Device{Serial: "stable-serial", Bus: 9, Dev: 9}, draapi.DeviceTypeHackRF)
	if first != second {
		t.Fatalf("serial-based name changed across reenumeration: %q != %q", first, second)
	}
}

func TestSanitizeDeviceName(t *testing.T) {
	if got := sanitizeDeviceName("HackRF Serial_One"); got != "hackrf-serial-one" {
		t.Fatalf("sanitized name = %q", got)
	}
	long := sanitizeDeviceName("hackrf-" + strings.Repeat("x", 100))
	if len(long) > 63 {
		t.Fatalf("name is too long: %d", len(long))
	}
}

func TestMissingSerialUsesStableSysfsPort(t *testing.T) {
	d := newTestDriver(t, "")
	d.fsys = usbFSWithDeviceAtPort("", 1, 2)
	if err := d.refreshDevices(); err != nil {
		t.Fatal(err)
	}
	if len(d.devices) != 1 {
		t.Fatalf("devices = %d", len(d.devices))
	}
	var name string
	for name = range d.devices {
		if d.devices[name].usb.Serial != "1-1" || d.devices[name].usb.Port != "1-1" {
			t.Fatalf("unexpected fallback identity: %#v", d.devices[name].usb)
		}
	}

	d.fsys = usbFSWithDeviceAtPort("", 9, 9)
	if err := d.refreshDevices(); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.devices[name]; !ok {
		t.Fatalf("serial-less device name changed after reenumeration: %q", name)
	}
}

func TestDriverResourcesSplitsLargeInventories(t *testing.T) {
	d := newTestDriver(t, "")
	d.devices = make(map[string]deviceInfo, 130)
	for i := range 130 {
		name := fmt.Sprintf("radio-%03d", i)
		d.devices[name] = deviceInfo{name: name}
	}
	resources := d.driverResourcesLocked()
	slices := resources.Pools["node-a"].Slices
	if len(slices) != 2 || len(slices[0].Devices) != 128 || len(slices[1].Devices) != 2 {
		t.Fatalf("unexpected slice sizes: %#v", slices)
	}
}

func TestRefreshDevicesAllowsMissingSerial(t *testing.T) {
	fsys := fstest.MapFS{
		"sys/bus/usb/devices/1-1/idVendor":  {Data: []byte("1d50\n")},
		"sys/bus/usb/devices/1-1/idProduct": {Data: []byte("6089\n")},
		"sys/bus/usb/devices/1-1/busnum":    {Data: []byte("1\n")},
		"sys/bus/usb/devices/1-1/devnum":    {Data: []byte("2\n")},
	}
	d, err := New(Options{Fsys: fsys, KubeClient: fake.NewClientset(), NodeName: "node-a", CDIDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.refreshDevices(); err != nil {
		t.Fatal(err)
	}
	if len(d.devices) != 1 {
		t.Fatalf("devices = %d, want one device with a generated identity", len(d.devices))
	}
}

func hackRFTestName() string {
	return deviceName(&usb.Device{Serial: "hackrf one", Bus: 1, Dev: 2}, draapi.DeviceTypeHackRF)
}

func rtlSdrTestName() string {
	return deviceName(&usb.Device{Serial: "rtl one", Bus: 1, Dev: 3}, draapi.DeviceTypeRtlSdr)
}

func usbFSWithDeviceAtPort(serial string, bus, dev int) fstest.MapFS {
	prefix := "sys/bus/usb/devices/1-1"
	fsys := fstest.MapFS{
		prefix + "/idVendor":  {Data: []byte("1d50\n")},
		prefix + "/idProduct": {Data: []byte("6089\n")},
		prefix + "/busnum":    {Data: []byte(fmt.Sprintf("%d\n", bus))},
		prefix + "/devnum":    {Data: []byte(fmt.Sprintf("%d\n", dev))},
	}
	if serial != "" {
		fsys[prefix+"/serial"] = &fstest.MapFile{Data: []byte(serial + "\n")}
	}
	return fsys
}

func newTestDriver(t *testing.T, statePath string) *Driver {
	t.Helper()
	fsys := fstest.MapFS{
		"sys/bus/usb/devices/1-1/idVendor":  {Data: []byte("1d50\n")},
		"sys/bus/usb/devices/1-1/idProduct": {Data: []byte("6089\n")},
		"sys/bus/usb/devices/1-1/busnum":    {Data: []byte("1\n")},
		"sys/bus/usb/devices/1-1/devnum":    {Data: []byte("2\n")},
		"sys/bus/usb/devices/1-1/serial":    {Data: []byte("hackrf one\n")},
		"sys/bus/usb/devices/1-2/idVendor":  {Data: []byte("0bda\n")},
		"sys/bus/usb/devices/1-2/idProduct": {Data: []byte("2838\n")},
		"sys/bus/usb/devices/1-2/busnum":    {Data: []byte("1\n")},
		"sys/bus/usb/devices/1-2/devnum":    {Data: []byte("3\n")},
		"sys/bus/usb/devices/1-2/serial":    {Data: []byte("rtl one\n")},
	}
	d, err := New(Options{
		Fsys:       fsys,
		KubeClient: fake.NewClientset(),
		NodeName:   "node-a",
		CDIDir:     t.TempDir(),
		StatePath:  statePath,
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func testClaim(uid types.UID, deviceName string) *resourcev1.ResourceClaim {
	return &resourcev1.ResourceClaim{
		ObjectMeta: metav1ObjectMeta(uid),
		Status: resourcev1.ResourceClaimStatus{
			Allocation: &resourcev1.AllocationResult{
				Devices: resourcev1.DeviceAllocationResult{
					Results: []resourcev1.DeviceRequestAllocationResult{{
						Request: "radio/hackrf",
						Driver:  draapi.DriverName,
						Pool:    "node-a",
						Device:  deviceName,
					}},
				},
			},
		},
	}
}

func metav1ObjectMeta(uid types.UID) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: string(uid), Namespace: "default", UID: uid}
}
