package driver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	resourcev1 "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"

	draapi "github.com/frelon/k8s-radio/internal/dra"
)

// ReconcileState reconciles persisted preparation state with live claims and
// the current USB inventory. It is called before the driver starts serving
// kubelet requests. Live claims are also used to rebuild state lost during a
// restart, rather than trusting only the persisted map.
func (d *Driver) ReconcileState(ctx context.Context, client kubernetes.Interface) error {
	if err := d.refreshDevices(); err != nil {
		return err
	}
	claims, err := client.ResourceV1().ResourceClaims("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list ResourceClaims for state reconciliation: %w", err)
	}
	desired := make(map[types.UID]*resourcev1.ResourceClaim, len(claims.Items))
	for i := range claims.Items {
		claim := &claims.Items[i]
		if claimHasDriverAllocation(claim, d.poolName) {
			desired[claim.UID] = claim
		}
	}

	// Remove state for claims that no longer exist or whose allocation no
	// longer matches before rebuilding anything from the live claim list.
	d.mu.Lock()
	for uid, prepared := range d.prepared {
		claim := desired[uid]
		if claim == nil || !preparedMatchesClaim(prepared, claim, d.poolName) {
			if err := d.removePreparedClaimLocked(uid, prepared); err != nil {
				d.mu.Unlock()
				return err
			}
		}
	}
	d.mu.Unlock()

	for uid, claim := range desired {
		if !d.claimDevicesPresent(claim, d.poolName) {
			// A disconnected radio must not leave a stale CDI file or an
			// ownership record behind. Kubelet can prepare it after reconnect.
			d.mu.Lock()
			err := d.removePreparedClaimLocked(uid, d.prepared[uid])
			d.mu.Unlock()
			if err != nil {
				return err
			}
			continue
		}
		if _, err := d.prepareClaim(claim); err != nil {
			return fmt.Errorf("rebuild preparation for claim %s: %w", uid, err)
		}
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	preparedUIDs := make(map[types.UID]bool, len(d.prepared))
	for uid := range d.prepared {
		preparedUIDs[uid] = true
	}
	if err := d.removeOrphanCDIFilesLocked(preparedUIDs); err != nil {
		return err
	}
	if err := d.saveStateLocked(); err != nil {
		return fmt.Errorf("persist reconciled claim state: %w", err)
	}
	return nil
}

func (d *Driver) claimDevicesPresent(claim *resourcev1.ResourceClaim, poolName string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if claim == nil || claim.Status.Allocation == nil {
		return false
	}
	for _, allocation := range claim.Status.Allocation.Devices.Results {
		if allocation.Driver != draapi.DriverName || allocation.Pool != poolName {
			continue
		}
		if allocation.ShareID != nil {
			return false
		}
		if _, ok := d.devices[allocation.Device]; !ok {
			return false
		}
	}
	return true
}

// removeOrphanCDIFilesLocked removes files owned by this driver that do not
// belong to a currently prepared claim. Other drivers' CDI files are untouched.
func (d *Driver) removeOrphanCDIFilesLocked(preparedUIDs map[types.UID]bool) error {
	entries, err := os.ReadDir(d.cdiDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read CDI directory: %w", err)
	}
	prefix := draapi.DriverName + "_"
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		keep := false
		for uid := range preparedUIDs {
			if strings.Contains(entry.Name(), string(uid)) {
				keep = true
				break
			}
		}
		if keep {
			continue
		}
		file := filepath.Join(d.cdiDir, entry.Name())
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove orphan CDI file %s: %w", file, err)
		}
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
