// Command nimcode is the NimCode terminal AI development environment.
package main

import (
	"os"

	"github.com/nimcode/nimcode/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
