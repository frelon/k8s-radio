package driver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	resourcev1 "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"

	draapi "github.com/frelon/k8s-radio/internal/dra"
)

// ReconcileState reconciles persisted preparation state with live claims and
// the current USB inventory. It is called before the driver starts serving
// kubelet requests.
func (d *Driver) ReconcileState(ctx context.Context, client kubernetes.Interface) error {
	if err := d.refreshDevices(); err != nil {
		return err
	}
	claims, err := client.ResourceV1().ResourceClaims("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list ResourceClaims for state reconciliation: %w", err)
	}
	live := make(map[types.UID]*resourcev1.ResourceClaim, len(claims.Items))
	for i := range claims.Items {
		claim := &claims.Items[i]
		live[claim.UID] = claim
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	for uid, prepared := range d.prepared {
		claim := live[uid]
		if claim == nil || !claimHasDriverAllocation(claim, d.poolName) || !preparedMatchesClaim(prepared, claim, d.poolName) {
			if err := d.removePreparedClaimLocked(uid, prepared); err != nil {
				return err
			}
			continue
		}
		for i := range prepared.Devices {
			device := &prepared.Devices[i]
			info, ok := d.devices[device.DeviceName]
			if !ok {
				// Keep the state so preparation can succeed if the radio is
				// reconnected, but do not return a false ready result.
				continue
			}
			if info.usb.DevicePath() != device.HostPath {
				device.HostPath = info.usb.DevicePath()
			}
			if err := writeCDIFile(device.CDIFile, device.CDIDeviceID, device.HostPath); err != nil {
				return fmt.Errorf("restore CDI file for claim %s: %w", uid, err)
			}
		}
	}
	if err := d.saveStateLocked(); err != nil {
		return fmt.Errorf("persist reconciled claim state: %w", err)
	}
	return nil
}

func claimHasDriverAllocation(claim *resourcev1.ResourceClaim, poolName string) bool {
	if claim == nil || claim.Status.Allocation == nil {
		return false
	}
	for _, allocation := range claim.Status.Allocation.Devices.Results {
		if allocation.Driver == draapi.DriverName && allocation.Pool == poolName {
			return true
		}
	}
	return false
}

func preparedMatchesClaim(prepared *preparedClaim, claim *resourcev1.ResourceClaim, poolName string) bool {
	if claim == nil || claim.Status.Allocation == nil {
		return false
	}
	for _, device := range prepared.Devices {
		found := false
		for _, allocation := range claim.Status.Allocation.Devices.Results {
			if allocation.Driver == draapi.DriverName && allocation.Pool == poolName && allocation.Device == device.DeviceName && allocation.ShareID == nil {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// removePreparedClaimLocked removes a claim's files and ownership while d.mu
// is held. It also removes files whose state was lost during a restart.
func (d *Driver) removePreparedClaimLocked(uid types.UID, prepared *preparedClaim) error {
	if prepared != nil {
		for _, device := range prepared.Devices {
			if err := os.Remove(device.CDIFile); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("remove CDI file %s: %w", device.CDIFile, err)
			}
		}
	}
	if err := d.removeClaimFilesLocked(uid); err != nil {
		return err
	}
	d.releaseDeviceOwnersLocked(uid)
	delete(d.prepared, uid)
	return d.saveStateLocked()
}

func (d *Driver) removeClaimFilesLocked(uid types.UID) error {
	matches, err := filepath.Glob(filepath.Join(d.cdiDir, "*"+string(uid)+"*"))
	if err != nil {
		return fmt.Errorf("find CDI files for claim %s: %w", uid, err)
	}
	for _, file := range matches {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove CDI file %s: %w", file, err)
		}
	}
	return nil
}

func (d *Driver) releaseDeviceOwnersLocked(uid types.UID) {
	for device, owner := range d.deviceOwners {
		if owner == uid {
			delete(d.deviceOwners, device)
		}
	}
}
