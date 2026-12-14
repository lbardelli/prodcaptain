// Command prodcaptain is the ProdCaptain command line.
package main

import (
	"os"

	"prodcaptain/internal/app"
)

func main() {
	os.Exit(app.Main(os.Args[1:], os.Stdout, os.Stderr))
}
