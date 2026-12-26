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
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	rtlSdrGroupName        = "rtlsdr"
	defaultRtlSdrGroupFile = "/host/etc/group"
)

func discoverRtlSdrSupplementalGroups(path string) []int64 {
	groupID, err := lookupGroupID(path)
	if err != nil {
		setupLog.Error(err, "Could not determine RTL-SDR group; continuing without supplemental groups")
		return nil
	}
	setupLog.Info("Found RTL-SDR group", "group", rtlSdrGroupName, "gid", groupID)
	return []int64{groupID}
}

func lookupGroupID(path string) (int64, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("read group file: %w", err)
	}

	for line := range strings.SplitSeq(string(contents), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		if len(fields) < 3 || fields[0] != rtlSdrGroupName {
			continue
		}
		groupID, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || groupID <= 0 {
			return 0, fmt.Errorf("invalid GID for group %q", rtlSdrGroupName)
		}
		return groupID, nil
	}
	return 0, fmt.Errorf("group %q not found in %s", rtlSdrGroupName, path)
}
