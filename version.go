package main

import (
	_ "embed"
	"runtime"
	"strings"
)

//go:embed synology/INFO
var packageInfo string

// Set by the Synology build script in RFC3339 UTC format.
var buildTime string

func buildInfo() map[string]string {
	info := map[string]string{
		"builtAt": buildTime, "go": runtime.Version(), "platform": runtime.GOOS + "/" + runtime.GOARCH,
	}
	for _, line := range strings.Split(packageInfo, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		if key == "version" {
			version, build, _ := strings.Cut(strings.Trim(value, `"`), "-")
			info["version"], info["build"] = version, build
			break
		}
	}
	return info
}
