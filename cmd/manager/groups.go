package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	rtlSdrGroupName  = "rtlsdr"
	hackRFGroupName  = "hackrf"
	defaultGroupFile = "/host/etc/group"
)

func discoverSupplementalGroups(path, groupName string) []int64 {
	groupID, err := lookupGroupID(path, groupName)
	if err != nil {
		setupLog.Error(err, "Could not determine device group; continuing without supplemental groups", "group", groupName)
		return nil
	}
	setupLog.Info("Found device group", "group", groupName, "gid", groupID)
	return []int64{groupID}
}

func lookupGroupID(path, groupName string) (int64, error) {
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
		if len(fields) < 3 || fields[0] != groupName {
			continue
		}
		groupID, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || groupID <= 0 {
			return 0, fmt.Errorf("invalid GID for group %q", groupName)
		}
		return groupID, nil
	}
	return 0, fmt.Errorf("group %q not found in %s", groupName, path)
}
