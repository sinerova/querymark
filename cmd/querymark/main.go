// Command querymark is Querymark's desktop app: it benchmarks DNS
// resolvers and shows which is fastest for this computer, with charts,
// statistics, conclusions and a history of past runs.
package main

import (
	_ "embed"
	"flag"
	"os"
	"runtime/debug"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"

	"github.com/sinerova/querymark/internal/gui"
)

// appID identifies the app to the OS and names its preferences store.
const appID = "io.github.sinerova.querymark"

// version is set at build time with -ldflags "-X main.version=v1.2.3".
var version = "dev"

//go:generate go run ../../internal/winres -windows-only

//go:embed Icon.png
var icon []byte

func main() {
	// Keep Go's heap headroom tight for a desktop GUI app unless the
	// caller explicitly tuned GOGC.
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(50)
	}

	// quic-go warns on stderr when it cannot enlarge socket buffers; the
	// benchmark's traffic is far too light for that to matter.
	if os.Getenv("QUIC_GO_DISABLE_RECEIVE_BUFFER_WARNING") == "" {
		os.Setenv("QUIC_GO_DISABLE_RECEIVE_BUFFER_WARNING", "true")
	}

	autorun := flag.Bool("run", false, "start a benchmark as soon as the window opens")
	flag.Parse()

	a := app.NewWithID(appID)
	a.SetIcon(fyne.NewStaticResource("Icon.png", icon))
	gui.Run(a, versionString(), gui.Options{RunOnStart: *autorun})
}

func versionString() string {
	if version != "dev" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				return "dev-" + s.Value[:7]
			}
		}
	}
	return version
}
