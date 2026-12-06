// Command package builds the kos-dashboard extension package and the system
// component that installs it. It is the repository's build entry: the only way
// an installable artifact is produced.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/tsic404/kos-dashboard/internal/artifact"
)

func main() {
	out := flag.String("output", "dist", "directory the artifact is written to")
	flag.Parse()

	result, err := artifact.Write(*out)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("%s\n%s\n%s\n", result.Archive, result.Digest, result.Component)
}
