package driver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type cdiSpec struct {
	CDIVersion string      `json:"cdiVersion"`
	Kind       string      `json:"kind"`
	Devices    []cdiDevice `json:"devices"`
}

type cdiDevice struct {
	Name           string           `json:"name"`
	ContainerEdits cdiContainerEdit `json:"containerEdits"`
}

type cdiContainerEdit struct {
	DeviceNodes []cdiDeviceNode `json:"deviceNodes"`
}

type cdiDeviceNode struct {
	Path        string `json:"path"`
	Permissions string `json:"permissions"`
}

// writeCDIFile writes one CDI device that maps the allocated host USB node to
// the same path in the workload container.
func writeCDIFile(fileName, cdiID, hostPath string) error {
	uniqueName := cdiID
	for i := 0; i < len(cdiID); i++ {
		if cdiID[i] == '=' {
			uniqueName = cdiID[i+1:]
			break
		}
	}
	if uniqueName == cdiID || uniqueName == "" {
		return fmt.Errorf("invalid CDI device ID %q", cdiID)
	}

	spec := cdiSpec{
		CDIVersion: "0.3.0",
		Kind:       "spec",
		Devices: []cdiDevice{{
			Name: uniqueName,
			ContainerEdits: cdiContainerEdit{
				DeviceNodes: []cdiDeviceNode{{Path: hostPath, Permissions: "rw"}},
			},
		}},
	}
	data, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal CDI spec: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(fileName), 0o755); err != nil {
		return fmt.Errorf("create CDI directory: %w", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(fileName), ".cdi-")
	if err != nil {
		return fmt.Errorf("create temporary CDI spec: %w", err)
	}
	temporaryName := temporary.Name()
	defer func() { _ = os.Remove(temporaryName) }()
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write CDI spec: %w", err)
	}
	if err := temporary.Chmod(0o644); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryName, fileName); err != nil {
		return fmt.Errorf("install CDI spec: %w", err)
	}
	return nil
}
