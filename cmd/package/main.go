// Command package builds the kos-dashboard extension package and the system
// component that installs it. It is the repository's build entry: the only way
// an installable artifact is produced.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/tsic404/kos-dashboard/internal/artifact"
	"github.com/tsic404/kos-dashboard/pkg/dock"
)

func main() {
	out := flag.String("output", "dist", "directory the artifact is written to")
	controllerImage := flag.String("controller-image", dock.ControllerImage,
		"digest-pinned image the installation runs for the entry controller; required for a release package")
	flag.Parse()

	dock.ControllerImage = *controllerImage
	if dock.ControllerImage == "" {
		fmt.Fprintln(os.Stderr, "warning: no -controller-image; the package declares no controller runtime")
	}

	result, err := artifact.Write(*out)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("%s\n%s\n%s\n", result.Archive, result.Digest, result.Component)
}
