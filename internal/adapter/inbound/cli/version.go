package cli

import (
	"fmt"
	"runtime/debug"
	"strings"
)

const devVersion = "(dev)"

// versionText describes the build: the version given at link time, else the
// module version (go install …@vX), else the VCS revision go build stamped.
func versionText(version string, info *debug.BuildInfo) string {
	if info == nil {
		return "butterbot " + version + "\n"
	}
	var revision, timestamp string
	var modified bool
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.time":
			timestamp = setting.Value
		case "vcs.modified":
			modified = setting.Value == "true"
		}
	}
	if version == devVersion {
		switch {
		case info.Main.Version != "" && info.Main.Version != "(devel)":
			version = info.Main.Version
		case revision != "":
			version = shortRevision(revision)
			if modified {
				version += "-dirty"
			}
		}
	}
	var text strings.Builder
	fmt.Fprintf(&text, "butterbot %s\n", version)
	if revision != "" {
		fmt.Fprintf(&text, "  commit:  %s\n", revision)
	}
	if timestamp != "" {
		fmt.Fprintf(&text, "  date:    %s\n", timestamp)
	}
	fmt.Fprintf(&text, "  go:      %s\n", info.GoVersion)
	return text.String()
}

func shortRevision(revision string) string {
	if len(revision) > 12 {
		return revision[:12]
	}
	return revision
}

func buildVersionText(version string) string {
	if version == "" {
		version = devVersion
	}
	info, _ := debug.ReadBuildInfo()
	return versionText(version, info)
}
