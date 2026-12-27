// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	sdkseed "github.com/eshu-hq/eshu-sdk/collector/seed"

	component "github.com/eshu-hq/eshu-collector-jira"
	collector "github.com/eshu-hq/eshu-collector-jira/internal/collector"
	"github.com/eshu-hq/eshu-collector-jira/internal/scopecursor"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv); err != nil {
		fmt.Fprintf(os.Stderr, "collector: %v\n", err)
		os.Exit(1)
	}
}

// run dispatches on the first argument: "seed" installs the binary and
// manifest, anything else serves one claim.
func run(
	ctx context.Context,
	args []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
	getenv func(string) string,
) error {
	if len(args) > 0 && args[0] == "seed" {
		return runSeed(args[1:], stdout, getenv)
	}
	return runClaim(ctx, args, stdin, stdout, stderr, getenv, time.Now)
}

// runSeed implements `collector seed --dest DIR [--image-ref REF@sha256:DIGEST]`
// through the shared SDK seed command: it installs this binary (0755) and the
// embedded manifest (0644) idempotently, stamping --image-ref or
// COLLECTOR_IMAGE_REF into the manifest's artifact image. Failures wrap the
// SDK's ErrUsage, ErrInvalidImageRef, and ErrManifestImage sentinels.
func runSeed(args []string, stdout io.Writer, getenv func(string) string) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("seed: resolve own executable: %w", err)
	}
	return sdkseed.Run(args, stdout, getenv, executable, component.ManifestYAML)
}

func runClaim(
	ctx context.Context,
	args []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
	getenv func(string) string,
	now func() time.Time,
) error {
	flags := flag.NewFlagSet("collector", flag.ContinueOnError)
	flags.SetOutput(stderr)
	// --sdk-stdio is the documented process-adapter argument. Serving one
	// claim from stdin is the only claim mode, so the flag only has to parse.
	flags.Bool("sdk-stdio", true, "read one collector SDK host request from stdin")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	request, err := collector.ParseRequest(stdin)
	if err != nil {
		return err
	}
	handler := collector.Handler{Getenv: getenv, Now: now, Log: stderr}
	result, update := handler.HandleWithCursor(ctx, request)
	return writeResult(stdout, stderr, result, update)
}

// writeResult encodes the claim result with its optional host scope cursor.
// A cursor that fails wire validation is never sent as-is: the host would
// reject the whole result. On a committed complete or partial result, it is
// replaced with the unconfirmed sentinel so the host clears any stale
// watermark and forces a full collection on the next claim; on unchanged,
// retryable, or terminal results, it is dropped.
func writeResult(stdout io.Writer, stderr io.Writer, result sdk.Result, update *scopecursor.Update) error {
	if err := scopecursor.ValidateUpdate(update); err != nil {
		scopecursor.LogDecision(stderr, scopecursor.DecisionIgnoredInvalid, scopecursor.InvalidReasonBoundsExceeded)
		if result.State == sdk.ResultComplete || result.State == sdk.ResultPartial {
			update = collector.UnconfirmedCursorUpdate()
		} else {
			update = nil
		}
	}
	if err := scopecursor.Encode(stdout, result, update); err != nil {
		return fmt.Errorf("write result: %w", err)
	}
	return nil
}
