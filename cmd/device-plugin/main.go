package main

import (
	"flag"
	"log/slog"
	"os"
	"time"

	"github.com/kubevirt/device-plugin-manager/pkg/dpm"

	"github.com/frelon/k8s-radio/device-plugin/hackrf"
	rtlsdr "github.com/frelon/k8s-radio/device-plugin/rtl-sdr"
)

type RadioDeviceLister struct {
	ResUpdateChan chan dpm.PluginNameList
	Heartbeat     chan bool
}

func (l *RadioDeviceLister) GetResourceNamespace() string {
	return "frelon.se"
}

func (l *RadioDeviceLister) Discover(pluginListCh chan dpm.PluginNameList) {
	for {
		select {
		case newResourcesList := <-l.ResUpdateChan:
			pluginListCh <- newResourcesList
		case <-pluginListCh:
			return
		}
	}
}

func (l *RadioDeviceLister) NewPlugin(resourceLastName string) dpm.PluginInterface {
	if resourceLastName == rtlsdr.ResourceName {
		return rtlsdr.NewPlugin(l.Heartbeat, os.DirFS("/"))
	}

	if resourceLastName == hackrf.ResourceName {
		return hackrf.NewPlugin(l.Heartbeat, os.DirFS("/"))
	}

	slog.Error("Unknown resource", "name", resourceLastName)
	return nil
}

func main() {
	flag.Parse()

	slog.Info("Starting radio device plugin")

	l := RadioDeviceLister{
		ResUpdateChan: make(chan dpm.PluginNameList),
		Heartbeat:     make(chan bool),
	}

	pulse := 2
	go func() {
		slog.Info("Heartbeat", "pulse", pulse)

		for {
			time.Sleep(time.Second * time.Duration(pulse))
			l.Heartbeat <- true
		}
	}()

	manager := dpm.NewManager(&l)

	go func() {
		l.ResUpdateChan <- []string{
			rtlsdr.ResourceName,
			hackrf.ResourceName,
		}
	}()

	manager.Run()
}
