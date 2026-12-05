package main

import (
	"flag"
	"os"
)

// options holds the parsed tether-control-daemon flags.
type options struct {
	debug bool
}

// parseFlags defines the tether-control-daemon command line. It takes no positional
// arguments; it reads configuration from the environment and ~/.tether/config.
func parseFlags(args []string) (options, error) {
	fs := flag.NewFlagSet("tether-control-daemon", flag.ContinueOnError)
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
