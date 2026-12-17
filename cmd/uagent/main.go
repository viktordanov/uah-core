// Command uagent supervises one run and reports its answer and statistics.
package main

import "github.com/viktordanov/uah-core/run/cli"

// Override with -ldflags "-X main.version=...".
var version = "dev"

func main() { cli.Main(version) }
