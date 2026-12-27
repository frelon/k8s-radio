package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLookupGroupID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "group")
	contents := "# comment\nroot:x:0:\nrtlsdr:x:462:\nhackrf:x:458:\nother:x:1000:\n"
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		groupName string
		want      int64
	}{
		{groupName: rtlSdrGroupName, want: 462},
		{groupName: hackRFGroupName, want: 458},
	} {
		t.Run(test.groupName, func(t *testing.T) {
			groupID, err := lookupGroupID(path, test.groupName)
			if err != nil {
				t.Fatalf("lookupGroupID() error = %v", err)
			}
			if groupID != test.want {
				t.Fatalf("group ID = %d, want %d", groupID, test.want)
			}
		})
	}
}

func TestLookupGroupIDNotFound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "group")
	if err := os.WriteFile(path, []byte("root:x:0:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := lookupGroupID(path, rtlSdrGroupName); err == nil {
		t.Fatal("expected missing group to return an error")
	}
}

func TestLookupGroupIDRejectsInvalidGID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "group")
	if err := os.WriteFile(path, []byte("rtlsdr:x:not-a-number:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := lookupGroupID(path, rtlSdrGroupName); err == nil {
		t.Fatal("expected invalid GID to return an error")
	}
}
