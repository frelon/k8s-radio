package driver

import (
	"os"
	"path/filepath"
	"testing"

	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/dynamic-resource-allocation/kubeletplugin"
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

func TestClearResourcesPublishesEmptyPool(t *testing.T) {
	d := newTestDriver(t, "")
	d.devices["radio-test"] = deviceInfo{name: "radio-test"}
	if err := d.ClearResources(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(d.devices) != 0 {
		t.Fatal("driver devices were not cleared")
	}
	slices := d.driverResourcesLocked().Pools["node-a"].Slices
	if len(slices) != 1 || len(slices[0].Devices) != 0 {
		t.Fatalf("expected an empty pool, got %#v", slices)
	}
}
