package main

import (
	"flag"
	"os"
)

// options holds the parsed tetherd flags.
type options struct {
	debug bool
}

// parseFlags defines the tetherd command line. tetherd takes no positional
// arguments; it reads configuration from the environment and ~/.tether/config.
func parseFlags(args []string) (options, error) {
	fs := flag.NewFlagSet("tetherd", flag.ContinueOnError)
	var o options
	fs.BoolVar(&o.debug, "v", false, "enable wire-level debug logging")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if o.debug {
		_ = os.Setenv("TETHER_DEBUG", "1")
	}
	return o, nil
}
