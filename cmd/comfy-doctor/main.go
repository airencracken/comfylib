// SPDX-License-Identifier: AGPL-3.0-or-later
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/airencracken/comfylib/diagnostics"
)

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("comfy-doctor", flag.ContinueOnError)
	flags.SetOutput(stderr)
	probe := flags.Bool("probe", false, "request /healthz from the configured public origin")
	flags.Usage = func() { _, _ = fmt.Fprintln(stderr, "Usage: comfy-doctor [--probe] APP") }
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return 2
	}
	checks, err := diagnostics.Inspect(ctx, flags.Arg(0), *probe)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 2
	}
	result := 0
	for _, check := range checks {
		label := "OK"
		if !check.OK {
			label, result = "CHECK", 1
		}
		if _, err := fmt.Fprintf(stdout, "%s  %s. %s\n", label, check.Name, check.Note); err != nil {
			return 1
		}
	}
	return result
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}
