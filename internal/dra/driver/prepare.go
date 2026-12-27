package driver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/dynamic-resource-allocation/kubeletplugin"

	draapi "github.com/frelon/k8s-radio/internal/dra"
)

type preparedDevice struct {
	Request     string                                `json:"request"`
	PoolName    string                                `json:"poolName"`
	DeviceName  string                                `json:"deviceName"`
	CDIDeviceID string                                `json:"cdiDeviceID"`
	CDIFile     string                                `json:"cdiFile"`
	HostPath    string                                `json:"hostPath"`
	Attributes  map[string]resourcev1.DeviceAttribute `json:"attributes"`
}

type preparedClaim struct {
	UID       types.UID        `json:"uid"`
	Namespace string           `json:"namespace"`
	Name      string           `json:"name"`
	Devices   []preparedDevice `json:"devices"`
}

// PrepareResourceClaims prepares every allocation handled by this driver. A
// failure is reported on the affected claim so other claims can still proceed.
func (d *Driver) PrepareResourceClaims(_ context.Context, claims []*resourcev1.ResourceClaim) (map[types.UID]kubeletplugin.PrepareResult, error) {
	results := make(map[types.UID]kubeletplugin.PrepareResult, len(claims))
	for _, claim := range claims {
		if claim == nil {
			return nil, fmt.Errorf("resource claim must not be nil")
		}
		result, err := d.prepareClaim(claim)
		if err != nil {
			results[claim.UID] = kubeletplugin.PrepareResult{Err: err}
			continue
		}
		results[claim.UID] = result
	}
	return results, nil
}

func (d *Driver) prepareClaim(claim *resourcev1.ResourceClaim) (kubeletplugin.PrepareResult, error) {
	if claim == nil {
		return kubeletplugin.PrepareResult{}, fmt.Errorf("resource claim must not be nil")
	}
	if claim.UID == "" {
		return kubeletplugin.PrepareResult{}, fmt.Errorf("resource claim UID must not be empty")
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if existing := d.prepared[claim.UID]; existing != nil {
		for _, device := range existing.Devices {
			if _, ok := d.devices[device.DeviceName]; !ok {
				return kubeletplugin.PrepareResult{}, fmt.Errorf("allocated device %q is no longer present", device.DeviceName)
			}
			if owner := d.deviceOwners[device.DeviceName]; owner != claim.UID {
				return kubeletplugin.PrepareResult{}, fmt.Errorf("device %q is already prepared for another claim", device.DeviceName)
			}
			if _, err := os.Stat(device.CDIFile); err != nil {
				if !os.IsNotExist(err) {
					return kubeletplugin.PrepareResult{}, fmt.Errorf("check CDI file %s: %w", device.CDIFile, err)
				}
				if err := writeCDIFile(device.CDIFile, device.CDIDeviceID, device.HostPath); err != nil {
					return kubeletplugin.PrepareResult{}, fmt.Errorf("restore CDI file %s: %w", device.CDIFile, err)
				}
			}
		}
		return prepareResult(existing), nil
	}

	if claim.Status.Allocation == nil {
		return kubeletplugin.PrepareResult{}, fmt.Errorf("resource claim %s/%s has no allocation", claim.Namespace, claim.Name)
	}

	allocations := make([]resourcev1.DeviceRequestAllocationResult, 0)
	for _, allocation := range claim.Status.Allocation.Devices.Results {
		if allocation.Driver != draapi.DriverName {
			continue
		}
		if allocation.Pool != d.poolName {
			return kubeletplugin.PrepareResult{}, fmt.Errorf("allocation pool %q does not match driver pool %q", allocation.Pool, d.poolName)
		}
		if allocation.ShareID != nil {
			return kubeletplugin.PrepareResult{}, fmt.Errorf("shared allocations are not supported for radio devices")
		}
		allocations = append(allocations, allocation)
	}

	prepared := &preparedClaim{UID: claim.UID, Namespace: claim.Namespace, Name: claim.Name}
	seen := map[string]bool{}
	for i, allocation := range allocations {
		info, ok := d.devices[allocation.Device]
		if !ok {
			return kubeletplugin.PrepareResult{}, fmt.Errorf("allocated device %q is not present", allocation.Device)
		}
		if owner, ok := d.deviceOwners[allocation.Device]; ok && owner != claim.UID {
			return kubeletplugin.PrepareResult{}, fmt.Errorf("device %q is already prepared for another claim", allocation.Device)
		}
		if seen[allocation.Device] {
			return kubeletplugin.PrepareResult{}, fmt.Errorf("device %q is allocated more than once", allocation.Device)
		}
		seen[allocation.Device] = true

		uniqueName := fmt.Sprintf("%s-%d", claim.UID, i)
		cdiID := fmt.Sprintf("%s/radio=%s", draapi.DriverName, uniqueName)
		prepared.Devices = append(prepared.Devices, preparedDevice{
			Request:     allocation.Request,
			PoolName:    allocation.Pool,
			DeviceName:  allocation.Device,
			CDIDeviceID: cdiID,
			CDIFile:     filepath.Join(d.cdiDir, fmt.Sprintf("%s_radio_%s.json", draapi.DriverName, uniqueName)),
			HostPath:    info.usb.DevicePath(),
			Attributes:  metadataAttributes(info.attributes),
		})
	}

	written := make([]string, 0, len(prepared.Devices))
	for _, device := range prepared.Devices {
		if err := writeCDIFile(device.CDIFile, device.CDIDeviceID, device.HostPath); err != nil {
			for _, file := range written {
				_ = os.Remove(file)
			}
			return kubeletplugin.PrepareResult{}, err
		}
		written = append(written, device.CDIFile)
	}

	d.prepared[claim.UID] = prepared
	for _, device := range prepared.Devices {
		d.deviceOwners[device.DeviceName] = claim.UID
	}
	if err := d.saveStateLocked(); err != nil {
		delete(d.prepared, claim.UID)
		for _, device := range prepared.Devices {
			delete(d.deviceOwners, device.DeviceName)
			_ = os.Remove(device.CDIFile)
		}
		return kubeletplugin.PrepareResult{}, fmt.Errorf("persist prepared claim state: %w", err)
	}
	return prepareResult(prepared), nil
}

// UnprepareResourceClaims removes CDI files and releases device ownership. It
// is idempotent, including when the original ResourceClaim has been deleted.
func (d *Driver) UnprepareResourceClaims(_ context.Context, claims []kubeletplugin.NamespacedObject) (map[types.UID]error, error) {
	results := make(map[types.UID]error, len(claims))
	d.mu.Lock()
	defer d.mu.Unlock()

	for _, claim := range claims {
		prepared := d.prepared[claim.UID]
		if prepared == nil {
			results[claim.UID] = nil
			continue
		}

		var claimErr error
		for _, device := range prepared.Devices {
			if err := os.Remove(device.CDIFile); err != nil && !os.IsNotExist(err) {
				claimErr = fmt.Errorf("remove CDI file %s: %w", device.CDIFile, err)
			}
		}
		if claimErr != nil {
			// Keep ownership and prepared state intact so a later retry can
			// finish cleanup without losing track of the allocation.
			results[claim.UID] = claimErr
			continue
		}

		for _, device := range prepared.Devices {
			if d.deviceOwners[device.DeviceName] == claim.UID {
				delete(d.deviceOwners, device.DeviceName)
			}
		}
		delete(d.prepared, claim.UID)
		if err := d.saveStateLocked(); err != nil {
			d.prepared[claim.UID] = prepared
			for _, device := range prepared.Devices {
				d.deviceOwners[device.DeviceName] = claim.UID
			}
			results[claim.UID] = fmt.Errorf("persist prepared claim state: %w", err)
		}
	}
	return results, nil
}

func prepareResult(prepared *preparedClaim) kubeletplugin.PrepareResult {
	devices := make([]kubeletplugin.Device, 0, len(prepared.Devices))
	for _, device := range prepared.Devices {
		devices = append(devices, kubeletplugin.Device{
			Requests:     []string{device.Request},
			PoolName:     device.PoolName,
			DeviceName:   device.DeviceName,
			CDIDeviceIDs: []string{device.CDIDeviceID},
			Metadata: &kubeletplugin.DeviceMetadata{
				Attributes: device.Attributes,
			},
		})
	}
	return kubeletplugin.PrepareResult{Devices: devices}
}
