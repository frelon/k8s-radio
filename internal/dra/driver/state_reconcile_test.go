package driver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	resourcev1 "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/dynamic-resource-allocation/kubeletplugin"
	specs "tags.cncf.io/container-device-interface/specs-go"

	"github.com/frelon/k8s-radio/device-plugin/usb"
	draapi "github.com/frelon/k8s-radio/internal/dra"
)

func TestReconcileStateRemovesStaleClaims(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "prepared.json")
	d := newTestDriver(t, statePath)
	if err := d.refreshDevices(); err != nil {
		t.Fatal(err)
	}
	claim := testClaim("stale-claim", hackRFTestName())
	results, err := d.PrepareResourceClaims(t.Context(), []*resourcev1.ResourceClaim{claim})
	if err != nil || results[claim.UID].Err != nil {
		t.Fatalf("prepare failed: %v, %v", err, results[claim.UID].Err)
	}
	cdiFile := d.prepared[claim.UID].Devices[0].CDIFile

	if err := d.ReconcileState(t.Context(), fake.NewClientset()); err != nil {
		t.Fatal(err)
	}
	if len(d.prepared) != 0 || len(d.deviceOwners) != 0 {
		t.Fatalf("stale state was not removed: prepared=%#v owners=%#v", d.prepared, d.deviceOwners)
	}
	if _, err := os.Stat(cdiFile); !os.IsNotExist(err) {
		t.Fatalf("stale CDI file still exists: %v", err)
	}
}

func TestReconcileStateRestoresLiveClaimCDI(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "prepared.json")
	d := newTestDriver(t, statePath)
	if err := d.refreshDevices(); err != nil {
		t.Fatal(err)
	}
	claim := testClaim("live-claim", hackRFTestName())
	results, err := d.PrepareResourceClaims(t.Context(), []*resourcev1.ResourceClaim{claim})
	if err != nil || results[claim.UID].Err != nil {
		t.Fatalf("prepare failed: %v, %v", err, results[claim.UID].Err)
	}
	cdiFile := d.prepared[claim.UID].Devices[0].CDIFile
	if err := os.Remove(cdiFile); err != nil {
		t.Fatal(err)
	}

	if err := d.ReconcileState(t.Context(), fake.NewClientset(claim)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cdiFile); err != nil {
		t.Fatalf("live claim CDI file was not restored: %v", err)
	}
	if d.prepared[claim.UID] == nil {
		t.Fatal("live prepared claim was incorrectly removed")
	}
}

func TestReconcileStateRebuildsMissingState(t *testing.T) {
	d := newTestDriver(t, "")
	claim := testClaim("rebuilt-claim", hackRFTestName())
	if err := d.ReconcileState(t.Context(), fake.NewClientset(claim)); err != nil {
		t.Fatal(err)
	}
	prepared := d.prepared[claim.UID]
	if prepared == nil || len(prepared.Devices) != 1 {
		t.Fatalf("live claim state was not rebuilt: %#v", d.prepared)
	}
	if d.deviceOwners[hackRFTestName()] != claim.UID {
		t.Fatalf("device ownership was not rebuilt: %#v", d.deviceOwners)
	}
	if _, err := os.Stat(prepared.Devices[0].CDIFile); err != nil {
		t.Fatalf("rebuilt CDI file is missing: %v", err)
	}
}

func TestReconcileStateRemovesOrphanFilesWithoutState(t *testing.T) {
	d := newTestDriver(t, "")
	uid := types.UID("orphan-without-state")
	cdiID, file := d.newCDIIdentity(uid, 0, "instance")
	if err := writeCDIFile(file, cdiID, "/dev/bus/usb/001/002"); err != nil {
		t.Fatal(err)
	}
	if err := d.ReconcileState(t.Context(), fake.NewClientset()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("orphan CDI file still exists: %v", err)
	}
}

func TestUnprepareUnknownClaimRemovesOrphanedFiles(t *testing.T) {
	d := newTestDriver(t, "")
	uid := types.UID("orphaned-claim")
	cdiID := "radio.frelon.se/radio=radio-" + string(uid) + "-0"
	file := filepath.Join(d.cdiDir, "radio.frelon.se_radio_radio-"+string(uid)+"-0.json")
	if err := writeCDIFile(file, cdiID, "/dev/bus/usb/001/002"); err != nil {
		t.Fatal(err)
	}

	results, err := d.UnprepareResourceClaims(t.Context(), []kubeletplugin.NamespacedObject{{UID: uid}})
	if err != nil {
		t.Fatal(err)
	}
	if results[uid] != nil {
		t.Fatal(results[uid])
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("orphaned CDI file still exists: %v", err)
	}
}

func TestReconcileStateRefreshesCDIHostPathAfterReenumeration(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "prepared.json")
	d := newTestDriver(t, statePath)
	d.fsys = usbFSWithDeviceAtPort("stable-serial", 1, 2)
	if err := d.refreshDevices(); err != nil {
		t.Fatal(err)
	}
	deviceName := deviceName(&usb.Device{Serial: "stable-serial", Bus: 1, Dev: 2}, draapi.DeviceTypeHackRF)
	claim := testClaim("reenumerated-claim", deviceName)
	results, err := d.PrepareResourceClaims(t.Context(), []*resourcev1.ResourceClaim{claim})
	if err != nil || results[claim.UID].Err != nil {
		t.Fatalf("prepare failed: %v, %v", err, results[claim.UID].Err)
	}
	oldDevice := d.prepared[claim.UID].Devices[0]
	cdiFile := oldDevice.CDIFile

	restarted := newTestDriver(t, statePath)
	restarted.cdiDir = d.cdiDir
	restarted.fsys = usbFSWithDeviceAtPort("stable-serial", 9, 9)
	if err := restarted.ReconcileState(t.Context(), fake.NewClientset(claim)); err != nil {
		t.Fatal(err)
	}
	prepared := restarted.prepared[claim.UID]
	if prepared == nil || len(prepared.Devices) != 1 {
		t.Fatalf("prepared state was not restored: %#v", restarted.prepared)
	}
	if got := prepared.Devices[0].HostPath; got != "/dev/bus/usb/009/009" {
		t.Fatalf("persisted host path = %q", got)
	}
	if prepared.Devices[0].CDIDeviceID == oldDevice.CDIDeviceID {
		t.Fatal("CDI device ID was reused after host path changed")
	}
	if prepared.Devices[0].CDIFile == cdiFile {
		t.Fatal("CDI file was reused after host path changed")
	}
	if _, err := os.Stat(cdiFile); !os.IsNotExist(err) {
		t.Fatalf("old CDI file still exists: %v", err)
	}
	data, err := os.ReadFile(prepared.Devices[0].CDIFile)
	if err != nil {
		t.Fatal(err)
	}
	var spec specs.Spec
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	if got := spec.Devices[0].ContainerEdits.DeviceNodes[0].Path; got != "/dev/bus/usb/009/009" {
		t.Fatalf("CDI host path = %q", got)
	}
}

func TestReconcileStatePreservesOtherPoolFiles(t *testing.T) {
	d := newTestDriver(t, "")
	d.poolName = "pool-a"
	claimA := testClaim("claim-a", hackRFTestName())
	claimA.Status.Allocation.Devices.Results[0].Pool = "pool-a"
	claimB := testClaim("claim-b", rtlSdrTestName())
	claimB.Status.Allocation.Devices.Results[0].Pool = "pool-b"

	originalPool := d.poolName
	d.poolName = "pool-b"
	cdiIDB, fileB := d.newCDIIdentity(claimB.UID, 0, "instance-b")
	d.poolName = originalPool
	if err := writeCDIFile(fileB, cdiIDB, "/dev/bus/usb/001/003"); err != nil {
		t.Fatal(err)
	}
	metadataB := filepath.Join(d.cdiDir, "radio.frelon.se_metadata_claim-b_radio.json")
	if err := os.WriteFile(metadataB, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, orphanA := d.newCDIIdentity(types.UID("deleted-a"), 0, "instance-a")
	if err := writeCDIFile(orphanA, "radio.frelon.se/radio=deleted-a", "/dev/bus/usb/001/002"); err != nil {
		t.Fatal(err)
	}

	if err := d.ReconcileState(t.Context(), fake.NewClientset(claimA, claimB)); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{fileB, metadataB} {
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("pool B file %s was removed: %v", file, err)
		}
	}
	if _, err := os.Stat(orphanA); !os.IsNotExist(err) {
		t.Fatalf("pool A orphan was not removed: %v", err)
	}
}

func TestClearResourcesDeletesOnlyOwnedSlices(t *testing.T) {
	nodeName := "node-a"
	otherNodeName := "node-b"
	client := fake.NewClientset(
		&resourcev1.ResourceSlice{
			Name: "radio-slice",
			Spec: resourcev1.ResourceSliceSpec{
				Driver: draapi.DriverName, NodeName: &nodeName,
				Pool: resourcev1.ResourcePool{Name: nodeName},
			},
		},
		&resourcev1.ResourceSlice{
			Name: "other-node-slice",
			Spec: resourcev1.ResourceSliceSpec{
				Driver: draapi.DriverName, NodeName: &otherNodeName,
				Pool: resourcev1.ResourcePool{Name: otherNodeName},
			},
		},
		&resourcev1.ResourceSlice{
			Name: "other-pool-slice",
			Spec: resourcev1.ResourceSliceSpec{
				Driver: draapi.DriverName, NodeName: &nodeName,
				Pool: resourcev1.ResourcePool{Name: "other-pool"},
			},
		},
	)
	d := newTestDriver(t, "")
	d.kubeClient = client
	if err := d.ClearResources(t.Context()); err != nil {
		t.Fatal(err)
	}
	remaining, err := client.ResourceV1().ResourceSlices().List(t.Context(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining.Items) != 2 {
		t.Fatalf("unexpected remaining ResourceSlices: %#v", remaining.Items)
	}
	remainingNames := map[string]bool{}
	for _, slice := range remaining.Items {
		remainingNames[slice.Name] = true
	}
	if !remainingNames["other-node-slice"] || !remainingNames["other-pool-slice"] {
		t.Fatalf("cleanup deleted another node or pool: %#v", remainingNames)
	}
}
