package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"path"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	metadatav1beta1 "k8s.io/dynamic-resource-allocation/api/metadata/v1beta1"
	"k8s.io/dynamic-resource-allocation/kubeletplugin"
	ctrl "sigs.k8s.io/controller-runtime"

	draapi "github.com/frelon/k8s-radio/internal/dra"
	"github.com/frelon/k8s-radio/internal/dra/driver"
)

func main() {
	nodeName := flag.String("node-name", os.Getenv("NODE_NAME"), "Name of the node running this driver")
	hostRoot := flag.String("host-root", "/", "Host filesystem root containing sys and dev")
	poolName := flag.String("pool-name", "", "Resource pool name (defaults to node name)")
	cdiDir := flag.String("cdi-dir", "/var/run/cdi", "Directory for generated CDI specifications")
	statePath := flag.String("state-path", "", "Prepared claim state file (defaults to a pool-specific path)")
	flag.Parse()

	if *nodeName == "" {
		slog.Error("Node name is required; set NODE_NAME or --node-name")
		os.Exit(1)
	}
	if *poolName == "" {
		*poolName = *nodeName
	}
	if *statePath == "" {
		*statePath = path.Join("/var/lib/kubelet/plugins", draapi.DriverName, "pools", draapi.PoolID(*poolName), "prepared.json")
	}

	config := ctrl.GetConfigOrDie()
	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		slog.Error("Could not create Kubernetes client", "error", err)
		os.Exit(1)
	}

	d, err := driver.New(driver.Options{
		Fsys:       os.DirFS(*hostRoot),
		KubeClient: clientset,
		NodeName:   *nodeName,
		PoolName:   *poolName,
		CDIDir:     *cdiDir,
		StatePath:  *statePath,
	})
	if err != nil {
		slog.Error("Could not initialize DRA driver", "error", err)
		os.Exit(1)
	}

	ctx := ctrl.SetupSignalHandler()
	if err := d.ReconcileState(ctx, clientset); err != nil {
		slog.Error("Could not reconcile persisted DRA state", "error", err)
		os.Exit(1)
	}

	helper, err := kubeletplugin.Start(ctx, d,
		kubeletplugin.DriverName(draapi.DriverName),
		kubeletplugin.KubeClient(clientset),
		kubeletplugin.NodeName(*nodeName),
		kubeletplugin.EnableDeviceMetadata(true, []schema.GroupVersion{metadatav1beta1.SchemeGroupVersion}),
	)
	if err != nil {
		slog.Error("Could not start DRA kubelet plugin", "error", err)
		os.Exit(1)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		// Stop the publisher first so it cannot recreate slices while cleanup
		// is waiting for their deletion.
		helper.Stop()
		if err := d.ClearResources(cleanupCtx); err != nil {
			slog.Error("Could not clear radio resources during shutdown", "error", err)
		}
	}()
	d.SetHelper(helper)

	if err := d.Refresh(ctx); err != nil {
		slog.Error("Could not publish initial radio resources", "error", err)
	}
	refreshDone := make(chan struct{})
	go func() {
		defer close(refreshDone)
		refreshLoop(ctx, d)
	}()

	slog.Info("DRA driver started", "node", *nodeName, "driver", draapi.DriverName)
	<-ctx.Done()
	<-refreshDone
}

func refreshLoop(ctx context.Context, d *driver.Driver) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := d.Refresh(ctx); err != nil {
				slog.Error("Could not refresh radio resources", "error", err)
			}
		}
	}
}
