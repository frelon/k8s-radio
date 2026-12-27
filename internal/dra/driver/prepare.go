package driver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"

	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/uuid"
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
	Instance    string                                `json:"instance"`
}

type preparedClaim struct {
	UID       types.UID        `json:"uid"`
	Namespace string           `json:"namespace"`
	Name      string           `json:"name"`
	PoolName  string           `json:"poolName"`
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
		if err := d.refreshPreparedClaim(claim, existing); err != nil {
			return kubeletplugin.PrepareResult{}, err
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

	prepared := &preparedClaim{UID: claim.UID, Namespace: claim.Namespace, Name: claim.Name, PoolName: d.poolName}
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

		instance := newInstanceID()
		cdiID, cdiFile := d.newCDIIdentity(claim.UID, i, instance)
		prepared.Devices = append(prepared.Devices, preparedDevice{
			Request:     allocation.Request,
			PoolName:    allocation.Pool,
			DeviceName:  allocation.Device,
			CDIDeviceID: cdiID,
			CDIFile:     cdiFile,
			HostPath:    info.usb.DevicePath(),
			Attributes:  metadataAttributes(info.attributes),
			Instance:    instance,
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
	if err := d.removeStaleCDIFilesLocked(claim.UID, prepared.Devices); err != nil {
		return kubeletplugin.PrepareResult{}, err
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
		err := d.removePreparedClaimLocked(claim.UID, prepared)
		if err != nil && prepared != nil && d.prepared[claim.UID] == nil {
			// The state save failed after the in-memory claim was removed.
			// Restore it so a retry does not lose track of the allocation.
			d.prepared[claim.UID] = prepared
			for _, device := range prepared.Devices {
				d.deviceOwners[device.DeviceName] = claim.UID
			}
		}
		results[claim.UID] = err
	}
	return results, nil
}

func (d *Driver) refreshPreparedClaim(claim *resourcev1.ResourceClaim, prepared *preparedClaim) error {
	if prepared.PoolName == "" {
		prepared.PoolName = d.poolName
		if err := d.saveStateLocked(); err != nil {
			return fmt.Errorf("persist claim pool: %w", err)
		}
	}
	for i := range prepared.Devices {
		if err := d.refreshPreparedDevice(claim, &prepared.Devices[i], i); err != nil {
			return err
		}
	}
	return d.removeStaleCDIFilesLocked(claim.UID, prepared.Devices)
}

func (d *Driver) refreshPreparedDevice(claim *resourcev1.ResourceClaim, device *preparedDevice, index int) error {
	info, ok := d.devices[device.DeviceName]
	if !ok {
		return fmt.Errorf("allocated device %q is no longer present", device.DeviceName)
	}
	if owner := d.deviceOwners[device.DeviceName]; owner != claim.UID {
		return fmt.Errorf("device %q is already prepared for another claim", device.DeviceName)
	}

	hostPath := info.usb.DevicePath()
	attributes := metadataAttributes(info.attributes)
	if device.HostPath == hostPath && device.Instance != "" {
		if err := writeCDIFile(device.CDIFile, device.CDIDeviceID, hostPath); err != nil {
			return fmt.Errorf("refresh CDI file %s: %w", device.CDIFile, err)
		}
		if !reflect.DeepEqual(device.Attributes, attributes) {
			oldAttributes := device.Attributes
			device.Attributes = attributes
			if err := d.saveStateLocked(); err != nil {
				device.Attributes = oldAttributes
				return fmt.Errorf("persist refreshed attributes: %w", err)
			}
		}
		return nil
	}

	oldDevice := *device
	instance := newInstanceID()
	cdiID, cdiFile := d.newCDIIdentity(claim.UID, index, instance)
	if err := writeCDIFile(cdiFile, cdiID, hostPath); err != nil {
		return fmt.Errorf("write rotated CDI file %s: %w", cdiFile, err)
	}
	device.Instance = instance
	device.CDIDeviceID = cdiID
	device.CDIFile = cdiFile
	device.HostPath = hostPath
	device.Attributes = attributes
	if err := d.saveStateLocked(); err != nil {
		*device = oldDevice
		_ = os.Remove(cdiFile)
		return fmt.Errorf("persist rotated CDI identity: %w", err)
	}
	return nil
}

func (d *Driver) newCDIIdentity(claimUID types.UID, index int, instance string) (string, string) {
	poolID := draapi.PoolID(d.poolName)
	instanceID := draapi.HashID(instance)
	uniqueName := fmt.Sprintf("radio-%s-%d-%s", claimUID, index, instanceID)
	cdiID := fmt.Sprintf("%s/radio=%s", draapi.DriverName, uniqueName)
	fileName := fmt.Sprintf("%s_radio_%s_%s_%d_%s.json", draapi.DriverName, poolID, claimUID, index, instanceID)
	return cdiID, filepath.Join(d.cdiDir, fileName)
}

func newInstanceID() string {
	return string(uuid.NewUUID())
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
