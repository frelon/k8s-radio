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
