// Package driver implements the node-local DRA driver for SDR devices.
package driver

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"sync"
	"time"

	"github.com/frelon/k8s-radio/device-plugin/usb"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/dynamic-resource-allocation/kubeletplugin"
)

// Options configures a Driver. Fsys must contain sys/bus/usb/devices. StatePath
// is optional; when set, prepared claim state is persisted across restarts.
type Options struct {
	Fsys      fs.FS
	NodeName  string
	PoolName  string
	CDIDir    string
	StatePath string
}

// Driver publishes USB devices and prepares their exclusive CDI allocations.
type Driver struct {
	fsys      fs.FS
	poolName  string
	cdiDir    string
	statePath string

	helper *kubeletplugin.Helper

	mu           sync.Mutex
	devices      map[string]deviceInfo
	prepared     map[types.UID]*preparedClaim
	deviceOwners map[string]types.UID
}

// New constructs a Driver and restores any persisted preparation state.
func New(options Options) (*Driver, error) {
	if options.Fsys == nil {
		return nil, fmt.Errorf("USB filesystem must not be nil")
	}
	if options.NodeName == "" {
		return nil, fmt.Errorf("node name must not be empty")
	}
	if options.PoolName == "" {
		options.PoolName = options.NodeName
	}
	if options.CDIDir == "" {
		options.CDIDir = "/var/run/cdi"
	}

	d := &Driver{
		fsys:         options.Fsys,
		poolName:     options.PoolName,
		cdiDir:       options.CDIDir,
		statePath:    options.StatePath,
		devices:      map[string]deviceInfo{},
		prepared:     map[types.UID]*preparedClaim{},
		deviceOwners: map[string]types.UID{},
	}
	if err := d.loadState(); err != nil {
		return nil, err
	}
	return d, nil
}

// SetHelper connects the driver to the kubelet plugin helper.
func (d *Driver) SetHelper(helper *kubeletplugin.Helper) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.helper = helper
}

// Refresh discovers current USB devices and publishes a complete ResourceSlice
// pool. An empty pool is published when no supported radios are present.
func (d *Driver) Refresh(ctx context.Context) error {
	if err := d.refreshDevices(); err != nil {
		return err
	}

	d.mu.Lock()
	helper := d.helper
	resources := d.driverResourcesLocked()
	d.mu.Unlock()
	if helper == nil {
		return nil
	}
	return helper.PublishResources(ctx, resources)
}

func (d *Driver) refreshDevices() error {
	connected, err := usb.ListDevices(d.fsys, supportedProducts)
	if err != nil {
		return fmt.Errorf("list USB devices: %w", err)
	}

	devices := make(map[string]deviceInfo, len(connected))
	for _, device := range connected {
		deviceType, err := deviceTypeForUSB(device)
		if err != nil {
			slog.Debug("Skipping unsupported USB device", "device", device.Serial, "error", err)
			continue
		}
		name := deviceName(device, deviceType)
		if _, exists := devices[name]; exists {
			slog.Warn("Skipping duplicate DRA device name", "name", name, "serial", device.Serial)
			continue
		}
		devices[name] = deviceInfo{
			name:       name,
			usb:        device,
			attributes: attributesForDevice(device, deviceType),
		}
	}

	d.mu.Lock()
	d.devices = devices
	d.mu.Unlock()
	return nil
}

// ClearResources publishes an empty pool so a gracefully stopped driver no
// longer advertises devices that it cannot prepare.
func (d *Driver) ClearResources(ctx context.Context) error {
	d.mu.Lock()
	helper := d.helper
	d.devices = map[string]deviceInfo{}
	resources := d.driverResourcesLocked()
	d.mu.Unlock()
	if helper == nil {
		return nil
	}
	return helper.PublishResources(ctx, resources)
}

// HandleError logs asynchronous helper errors. Publishing is retried by the
// main refresh loop, so these errors do not terminate the driver.
func (d *Driver) HandleError(_ context.Context, err error, msg string) {
	slog.Error("DRA driver error", "message", msg, "error", err)
}

// WatchHealthStatus reports currently connected devices and refreshes the
// device list periodically. Removed devices become unknown to the kubelet and
// disappear from the published ResourceSlice.
func (d *Driver) WatchHealthStatus(ctx context.Context, reports chan<- kubeletplugin.DeviceHealthReport) error {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		if err := d.refreshDevices(); err != nil {
			return err
		}
		d.mu.Lock()
		now := time.Now()
		health := make([]kubeletplugin.DeviceHealth, 0, len(d.devices))
		for _, info := range d.devices {
			health = append(health, kubeletplugin.DeviceHealth{
				PoolName:           d.poolName,
				DeviceName:         info.name,
				Health:             kubeletplugin.HealthStatusHealthy,
				LastUpdated:        now,
				HealthCheckTimeout: 10 * time.Second,
			})
		}
		d.mu.Unlock()

		select {
		case reports <- kubeletplugin.DeviceHealthReport{Devices: health}:
		case <-ctx.Done():
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Ensure the Driver implements the helper interface at compile time.
var _ kubeletplugin.DRAPlugin = (*Driver)(nil)
