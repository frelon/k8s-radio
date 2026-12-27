package driver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"tags.cncf.io/container-device-interface/pkg/parser"
	specs "tags.cncf.io/container-device-interface/specs-go"
)

// writeCDIFile writes one CDI device that maps the allocated host USB node to
// the same path in the workload container.
func writeCDIFile(fileName, cdiID, hostPath string) error {
	vendor, class, name, err := parser.ParseQualifiedName(cdiID)
	if err != nil {
		return fmt.Errorf("invalid CDI device ID %q: %w", cdiID, err)
	}

	spec := specs.Spec{
		Version: "0.5.0",
		Kind:    vendor + "/" + class,
		Devices: []specs.Device{{
			Name: name,
			ContainerEdits: specs.ContainerEdits{
				DeviceNodes: []*specs.DeviceNode{{Path: hostPath, Permissions: "rw"}},
			},
		}},
	}
	if err := specs.ValidateVersion(&spec); err != nil {
		return fmt.Errorf("invalid CDI spec: %w", err)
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
