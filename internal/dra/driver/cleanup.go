package driver

import (
	"context"
	"fmt"
	"time"

	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"

	draapi "github.com/frelon/k8s-radio/internal/dra"
)

// ClearResources synchronously deletes this driver's ResourceSlices for the
// node and waits until they are gone. It does not rely on the asynchronous
// ResourceSlice publisher during shutdown.
func (d *Driver) ClearResources(ctx context.Context) error {
	slices, err := d.ownedResourceSlices(ctx)
	if err != nil {
		return err
	}
	for i := range slices {
		slice := &slices[i]
		if err := d.kubeClient.ResourceV1().ResourceSlices().Delete(ctx, slice.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete ResourceSlice %s: %w", slice.Name, err)
		}
	}

	return wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 10*time.Second, true, func(ctx context.Context) (bool, error) {
		remaining, err := d.ownedResourceSlices(ctx)
		if err != nil {
			return false, err
		}
		return len(remaining) == 0, nil
	})
}

func (d *Driver) ownedResourceSlices(ctx context.Context) ([]resourcev1.ResourceSlice, error) {
	list, err := d.kubeClient.ResourceV1().ResourceSlices().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list ResourceSlices for cleanup: %w", err)
	}
	owned := make([]resourcev1.ResourceSlice, 0, len(list.Items))
	for _, slice := range list.Items {
		if slice.Spec.Driver == draapi.DriverName && slice.Spec.NodeName != nil && *slice.Spec.NodeName == d.nodeName && slice.Spec.Pool.Name == d.poolName {
			owned = append(owned, slice)
		}
	}
	return owned, nil
}
