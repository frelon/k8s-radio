/*
Copyright 2024.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLookupGroupID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "group")
	contents := "# comment\nroot:x:0:\nrtlsdr:x:462:\nother:x:1000:\n"
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}

	groupID, err := lookupGroupID(path)
	if err != nil {
		t.Fatalf("lookupGroupID() error = %v", err)
	}
	if groupID != 462 {
		t.Fatalf("group ID = %d, want 462", groupID)
	}
}

func TestLookupGroupIDNotFound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "group")
	if err := os.WriteFile(path, []byte("root:x:0:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := lookupGroupID(path); err == nil {
		t.Fatal("expected missing group to return an error")
	}
}

func TestLookupGroupIDRejectsInvalidGID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "group")
	if err := os.WriteFile(path, []byte("rtlsdr:x:not-a-number:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := lookupGroupID(path); err == nil {
		t.Fatal("expected invalid GID to return an error")
	}
}
