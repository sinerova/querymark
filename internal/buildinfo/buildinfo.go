// Package buildinfo tells which version of Querymark a program is.
package buildinfo

import "runtime/debug"

// Version is the running program's version. linked is the one set at link
// time, as releases do; without it, Go recorded the version "go install"
// fetched or the commit a checkout was at.
func Version(linked string) string {
	if linked != "" {
		return linked
	}
	info, _ := debug.ReadBuildInfo()
	return recorded(info)
}

func recorded(info *debug.BuildInfo) string {
	if info == nil {
		return "dev"
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 7 {
			return "dev+" + s.Value[:7]
		}
	}
	// A module "go install" fetched has a version but no commit.
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	return "dev"
}
