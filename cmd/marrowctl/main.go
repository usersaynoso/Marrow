// marrowctl is Marrow's companion CLI: break-glass auth reset, backups,
// diagnostics and tunnel checks.
package main

import (
	"os"

	"github.com/usersaynoso/marrow/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
