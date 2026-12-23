package buildinfo

import (
	"runtime/debug"
	"testing"
)

func TestVersion(t *testing.T) {
	if got := Version("v1.2.3"); got != "v1.2.3" {
		t.Errorf("a release build: %q", got)
	}
	commit := []debug.BuildSetting{{Key: "vcs", Value: "git"}, {Key: "vcs.revision", Value: "96f410705deb78982497fad7da63a7f9f887c0de"}}
	for _, tt := range []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"go install", &debug.BuildInfo{Main: debug.Module{Version: "v1.2.3"}}, "v1.2.3"},
		{"checkout", &debug.BuildInfo{Main: debug.Module{Version: "v1.2.4-0.20261222041900-96f410705deb"}, Settings: commit}, "dev+96f4107"},
		{"no commit", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, "dev"},
		{"nothing recorded", nil, "dev"},
	} {
		if got := recorded(tt.info); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
