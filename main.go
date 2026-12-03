package main

import (
	"os"

	"github.com/dcorbell/s3m/cmd"
)

func main() {
	os.Exit(cmd.Execute())
}
