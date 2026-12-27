package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/frelon/k8s-radio/device-plugin/usb"
	draapi "github.com/frelon/k8s-radio/internal/dra"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/dynamic-resource-allocation/resourceslice"
)

var supportedProducts = usb.ProductMap{
	// Realtek RTL2838UHIDIR.
	"0bda": {"2838"},
	// HackRF One.
	"1d50": {"6089"},
}

type deviceInfo struct {
	name       string
	usb        *usb.Device
	attributes map[resourcev1.QualifiedName]resourcev1.DeviceAttribute
}

func (d *Driver) driverResourcesLocked() resourceslice.DriverResources {
	devices := make([]resourcev1.Device, 0, len(d.devices))
	for _, info := range d.devices {
		devices = append(devices, resourcev1.Device{
			Name:       info.name,
			Attributes: info.attributes,
		})
	}
	sort.Slice(devices, func(i, j int) bool { return devices[i].Name < devices[j].Name })

	const maxDevicesPerSlice = 128
	slices := make([]resourceslice.Slice, 0, (len(devices)+maxDevicesPerSlice-1)/maxDevicesPerSlice)
	if len(devices) == 0 {
		slices = append(slices, resourceslice.Slice{})
	}
	for start := 0; start < len(devices); start += maxDevicesPerSlice {
		end := min(start+maxDevicesPerSlice, len(devices))
		slices = append(slices, resourceslice.Slice{Devices: devices[start:end]})
	}

	return resourceslice.DriverResources{
		Pools: map[string]resourceslice.Pool{
			d.poolName: {Slices: slices},
		},
	}
}

func deviceTypeForUSB(device *usb.Device) (draapi.DeviceType, error) {
	switch device.VendorID + "/" + device.ProductID {
	case "1d50/6089":
		return draapi.DeviceTypeHackRF, nil
	case "0bda/2838":
		return draapi.DeviceTypeRtlSdr, nil
	default:
		return "", fmt.Errorf("unsupported USB device %s/%s", device.VendorID, device.ProductID)
	}
}

func attributesForDevice(device *usb.Device, deviceType draapi.DeviceType) map[resourcev1.QualifiedName]resourcev1.DeviceAttribute {
	attributes := map[resourcev1.QualifiedName]resourcev1.DeviceAttribute{
		draapi.TypeAttribute:   stringAttribute(string(deviceType)),
		draapi.SerialAttribute: stringAttribute(device.Serial),
		draapi.BusAttribute:    intAttribute(int64(device.Bus)),
		draapi.DeviceAttribute: intAttribute(int64(device.Dev)),
		draapi.DevicePathAttr:  stringAttribute(device.DevicePath()),
		draapi.VendorIDAttr:    stringAttribute(device.VendorID),
		draapi.ProductIDAttr:   stringAttribute(device.ProductID),
		draapi.RxCapableAttr:   boolAttribute(true),
		draapi.TxCapableAttr:   boolAttribute(false),
	}

	switch deviceType {
	case draapi.DeviceTypeHackRF:
		attributes[draapi.ModelAttribute] = stringAttribute("HackRF One")
		attributes[draapi.MinFrequencyAttr] = intAttribute(1_000_000)
		attributes[draapi.MaxFrequencyAttr] = intAttribute(6_000_000_000)
		attributes[draapi.MaxSweepFrequencyAttr] = intAttribute(7_250_000_000)
		attributes[draapi.MinSampleRateAttr] = intAttribute(2_000_000)
		attributes[draapi.MaxSampleRateAttr] = intAttribute(20_000_000)
		attributes[draapi.TxCapableAttr] = boolAttribute(true)
	case draapi.DeviceTypeRtlSdr:
		attributes[draapi.ModelAttribute] = stringAttribute("RTL-SDR")
		attributes[draapi.MinFrequencyAttr] = intAttribute(24_000_000)
		attributes[draapi.MaxFrequencyAttr] = intAttribute(1_766_000_000)
		attributes[draapi.MaxSweepFrequencyAttr] = intAttribute(1_766_000_000)
		attributes[draapi.MinSampleRateAttr] = intAttribute(250_000)
		attributes[draapi.MaxSampleRateAttr] = intAttribute(3_200_000)
	}
	return attributes
}

func metadataAttributes(attributes map[resourcev1.QualifiedName]resourcev1.DeviceAttribute) map[string]resourcev1.DeviceAttribute {
	result := make(map[string]resourcev1.DeviceAttribute, len(attributes))
	for name, attribute := range attributes {
		result[string(name)] = attribute
	}
	return result
}

func deviceName(device *usb.Device, deviceType draapi.DeviceType) string {
	identity := device.Serial
	if identity == "" {
		identity = device.Port
	}
	if identity == "" {
		// Only synthetic devices without sysfs metadata need this fallback.
		identity = fmt.Sprintf("%d-%d", device.Bus, device.Dev)
	}
	base := string(deviceType) + "-" + identity
	if len(validation.IsDNS1123Label(base)) == 0 {
		// Preserve the simple, stable name whenever it is already valid.
		return base
	}

	// Unsafe or overlong identities need a deterministic suffix. Hash only
	// the serial (or port fallback), never bus/dev numbers for serial devices.
	base = sanitizeDeviceName(base)
	sum := sha256.Sum256([]byte(identity))
	suffix := hex.EncodeToString(sum[:4])
	maxBaseLength := 63 - len(suffix) - 1
	if len(base) > maxBaseLength {
		base = strings.TrimRight(base[:maxBaseLength], "-")
	}
	return base + "-" + suffix
}

func sanitizeDeviceName(value string) string {
	var name strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(value) {
		alphaNumeric := r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
		if alphaNumeric {
			name.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash && name.Len() > 0 {
			name.WriteByte('-')
			lastDash = true
		}
	}
	result := strings.Trim(name.String(), "-")
	if result == "" {
		result = "radio"
	}
	if len(result) <= 63 {
		return result
	}

	sum := sha256.Sum256([]byte(value))
	prefix := strings.TrimRight(result[:54], "-")
	return fmt.Sprintf("%s-%s", prefix, hex.EncodeToString(sum[:4]))
}

func stringAttribute(value string) resourcev1.DeviceAttribute {
	if len(value) > 64 {
		sum := sha256.Sum256([]byte(value))
		value = hex.EncodeToString(sum[:])
	}
	return resourcev1.DeviceAttribute{StringValue: &value}
}

func intAttribute(value int64) resourcev1.DeviceAttribute {
	return resourcev1.DeviceAttribute{IntValue: &value}
}

func boolAttribute(value bool) resourcev1.DeviceAttribute {
	return resourcev1.DeviceAttribute{BoolValue: &value}
}
