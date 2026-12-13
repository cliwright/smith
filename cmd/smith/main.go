package main

import "github.com/cliwright/smith/internal/cli"

// version is stamped at release time (goreleaser -X main.version=...);
// builds from source report "dev".
var version = "dev"

func main() {
	cli.Execute(version)
}
