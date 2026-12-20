package hackrf

import (
	"testing"
	"testing/fstest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"
)

func TestHackRF(t *testing.T) {
	RegisterFailHandler(Fail)

	RunSpecs(t, "HackRF Suite")
}

var _ = Describe("HackRF device-plugin", func() {
	It("discovers HackRF devices and allocates their USB device paths", func(ctx SpecContext) {
		fsys := fstest.MapFS{
			"sys/bus/usb/devices/1-2/idVendor":  {Data: []byte("1d50\n")},
			"sys/bus/usb/devices/1-2/idProduct": {Data: []byte("6089\n")},
			"sys/bus/usb/devices/1-2/busnum":    {Data: []byte("2\n")},
			"sys/bus/usb/devices/1-2/devnum":    {Data: []byte("8\n")},
			"sys/bus/usb/devices/1-2/serial":    {Data: []byte("hackrf-0001\n")},
			"sys/bus/usb/devices/1-3/idVendor":  {Data: []byte("0bda\n")},
			"sys/bus/usb/devices/1-3/idProduct": {Data: []byte("2838\n")},
			"sys/bus/usb/devices/1-3/busnum":    {Data: []byte("2\n")},
			"sys/bus/usb/devices/1-3/devnum":    {Data: []byte("9\n")},
			"sys/bus/usb/devices/1-3/serial":    {Data: []byte("rtl-0001\n")},
		}

		plugin := NewPlugin(make(chan bool), fsys)
		devices, err := plugin.UpdateDevices()
		Expect(err).NotTo(HaveOccurred())
		Expect(devices).To(HaveLen(1))
		Expect(devices[0].ID).To(Equal("hackrf-0001"))
		Expect(devices[0].Health).To(Equal(pluginapi.Healthy))

		response, err := plugin.Allocate(ctx, &pluginapi.AllocateRequest{
			ContainerRequests: []*pluginapi.ContainerAllocateRequest{
				{DevicesIds: []string{"hackrf-0001"}},
			},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(response.ContainerResponses).To(HaveLen(1))
		Expect(response.ContainerResponses[0].Devices).To(HaveLen(1))

		device := response.ContainerResponses[0].Devices[0]
		Expect(device.HostPath).To(Equal("/dev/bus/usb/002/008"))
		Expect(device.ContainerPath).To(Equal(device.HostPath))
		Expect(device.Permissions).To(Equal("rw"))
	})
})
