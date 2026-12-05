// Command upool gives every git worktree of a Unity project its own editor,
// so parallel AI agents stop fighting over one.
//
// The same binary is both the `upool` command and the `unity` shim: when it is
// started under the name "unity" it acts as the shim.
package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/czy-moyu/upool/internal/cli"
	"github.com/czy-moyu/upool/internal/shim"
)

// version is set with -ldflags "-X main.version=..." by the release build.
var version = "dev"

func main() {
	cli.Version = version
	as := os.Getenv("UPOOL_AS")
	os.Unsetenv("UPOOL_AS") // not inherited by editors or tools started from here
	if as != "upool" && isShimName(os.Args[0]) {
		os.Exit(shim.Run(os.Args[1:]))
	}
	os.Exit(cli.Main(os.Args[1:]))
}

func isShimName(argv0 string) bool {
	base := strings.ToLower(filepath.Base(argv0))
	base = strings.TrimSuffix(base, ".exe")
	return base == "unity"
}
