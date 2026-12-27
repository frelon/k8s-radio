package driver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

func (d *Driver) loadState() error {
	if d.statePath == "" {
		return nil
	}
	data, err := os.ReadFile(d.statePath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read prepared claim state: %w", err)
	}

	var claims []*preparedClaim
	if err := json.Unmarshal(data, &claims); err != nil {
		return fmt.Errorf("decode prepared claim state: %w", err)
	}
	for _, claim := range claims {
		if claim == nil || claim.UID == "" {
			return fmt.Errorf("prepared claim state contains an invalid claim")
		}
		if _, exists := d.prepared[claim.UID]; exists {
			return fmt.Errorf("prepared claim state contains duplicate claim %q", claim.UID)
		}
		for _, device := range claim.Devices {
			if owner, exists := d.deviceOwners[device.DeviceName]; exists && owner != claim.UID {
				return fmt.Errorf("device %q is owned by multiple prepared claims", device.DeviceName)
			}
			d.deviceOwners[device.DeviceName] = claim.UID
		}
		d.prepared[claim.UID] = claim
	}
	return nil
}

// saveStateLocked persists preparation state while d.mu is held.
func (d *Driver) saveStateLocked() error {
	if d.statePath == "" {
		return nil
	}
	claims := make([]*preparedClaim, 0, len(d.prepared))
	for _, claim := range d.prepared {
		claims = append(claims, claim)
	}
	sort.Slice(claims, func(i, j int) bool { return claims[i].UID < claims[j].UID })
	data, err := json.Marshal(claims)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(d.statePath), 0o755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(d.statePath), ".prepared-")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer func() { _ = os.Remove(temporaryName) }()
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryName, d.statePath)
}
