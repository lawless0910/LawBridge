// Command lawbridge gives offline Linux servers temporary, allowlisted internet
// access through the machine running it, over SSH.
package main

import (
	"os"

	"github.com/lawless0910/LawBridge/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
