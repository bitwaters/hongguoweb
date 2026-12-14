package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"log/slog"

	"hgweb/internal/api"
	"hgweb/internal/check"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, out, errOut io.Writer) int {
	usage := func() {
		fmt.Fprintln(errOut, "Usage: hgweb serve | hgweb check (-episodes FILE | -series ID)\nOne authorized episode ID per line (1 smoke, 20 batch). Use - for stdin.")
	}
	if len(args) == 1 && args[0] == "serve" {
		slog.SetDefault(slog.New(slog.NewJSONHandler(errOut, nil)))
		if err := api.Serve(ctx); err != nil {
			slog.Error("serve", "error", err)
			return 1
		}
		return 0
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		usage()
		return 0
	}
	if len(args) < 1 || args[0] != "check" {
		usage()
		return 2
	}
	f := flag.NewFlagSet("check", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	series := f.String("series", "", "authorized series ID")
	path := f.String("episodes", "", "authorized episode IDs")
	if err := f.Parse(args[1:]); err == flag.ErrHelp {
		usage()
		return 0
	} else if err != nil || (*path == "") == (*series == "") || f.NArg() != 0 {
		usage()
		return 2
	}
	runner, err := check.New(check.Config{APIProxy: os.Getenv("OHG_API_PROXY"), MediaProxy: os.Getenv("OHG_MEDIA_PROXY"), SignerURL: os.Getenv("OHG_SIGNER_URL")})
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 2
	}
	var ids []string
	if *series != "" {
		ids, err = runner.SeriesIDs(ctx, *series)
	} else {
		src := os.Stdin
		if *path != "-" {
			file, err := os.Open(*path)
			if err != nil {
				fmt.Fprintln(errOut, "cannot open episode file")
				return 2
			}
			defer file.Close()
			src = file
		}
		ids, err = check.ReadIDs(src)
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 2
	}
	report := runner.Run(ctx, ids)
	if err := json.NewEncoder(out).Encode(report); err != nil {
		return 2
	}
	if report.UpstreamPassed || (len(ids) == 1 && report.Success == 1) {
		return 0
	}
	return 1
}
