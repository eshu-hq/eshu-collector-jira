// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/scopecursor"
	sdkseed "github.com/eshu-hq/eshu-sdk/collector/seed"
	sdkotel "github.com/eshu-hq/eshu-sdk/otel"
	"github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract"
	"github.com/go-logr/logr"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	component "github.com/eshu-hq/eshu-collector-jira"
	collector "github.com/eshu-hq/eshu-collector-jira/internal/collector"
)

const (
	serviceName   = "eshu-collector-jira"
	componentName = "collector"
	runtimeRole   = "collector"
)

var silenceOTELOnce sync.Once

func silenceGlobalOTEL() {
	silenceOTELOnce.Do(func() {
		otel.SetErrorHandler(otel.ErrorHandlerFunc(func(error) {}))
		otel.SetLogger(logr.Discard())
	})
}

type telemetryRuntime interface {
	CollectTelemetry(context.Context) (*sdk.Telemetry, error)
	Shutdown(context.Context) error
}

type claimOptions struct {
	now                    func() time.Time
	disableGlobalProviders bool
	spanProcessor          sdktrace.SpanProcessor
	bootstrap              func(context.Context, sdkotel.CollectorConfig, sdk.Request) (context.Context, *sdkotel.CollectorRuntime, error)
	wrapRuntime            func(*sdkotel.CollectorRuntime) telemetryRuntime
}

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
	return runClaimWithOptions(ctx, args, stdin, stdout, stderr, getenv, claimOptions{now: time.Now})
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

func runClaimWithOptions(
	ctx context.Context,
	args []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
	getenv func(string) string,
	opts claimOptions,
) error {
	flags := flag.NewFlagSet("collector", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	// --sdk-stdio is the documented process-adapter argument. Serving one
	// claim from stdin is the only claim mode, so the flag only has to parse.
	flags.Bool("sdk-stdio", true, "read one collector SDK host request from stdin")
	if err := flags.Parse(args); err != nil {
		return errors.New("invalid flags")
	}
	if flags.NArg() > 0 {
		return errors.New("unexpected argument")
	}
	request, err := collector.ParseRequest(stdin)
	if err != nil {
		return err
	}

	silenceGlobalOTEL()
	claimCtx, logger, meter, tracer, rt := bootstrapTelemetry(ctx, request, stderr, opts)
	nowFn := opts.now
	if nowFn == nil {
		nowFn = time.Now
	}
	handler := collector.Handler{
		Getenv: getenv,
		Now:    nowFn,
		Log:    stderr,
		Logger: logger,
		Meter:  meter,
		Tracer: tracer,
	}
	result, update := handler.HandleWithCursor(claimCtx, request)

	shutdownCtx := context.WithoutCancel(claimCtx)
	update = sanitizeCursorUpdate(shutdownCtx, logger, result.State, update)

	if rt != nil {
		tel, telErr := rt.CollectTelemetry(shutdownCtx)
		if telErr != nil {
			collector.LogTelemetryWarn(shutdownCtx, logger, "collect_failed", 0, 0)
		} else if tel != nil {
			maxBytes := collector.EffectiveMaxResultBytes(request.Config)
			var dropped bool
			var encodedBytes int
			result, dropped, encodedBytes = collector.AttachTelemetryWithinBudget(result, update, tel, maxBytes)
			if dropped {
				collector.LogTelemetryWarn(shutdownCtx, logger, "result_budget_exceeded", maxBytes, encodedBytes)
			}
		}
		if shutdownErr := rt.Shutdown(shutdownCtx); shutdownErr != nil {
			collector.LogTelemetryWarn(shutdownCtx, logger, "shutdown_failed", 0, 0)
		}
	}

	return writeResult(stdout, stderr, result, update)
}

func bootstrapTelemetry(
	ctx context.Context,
	request collector.Request,
	stderr io.Writer,
	opts claimOptions,
) (context.Context, *slog.Logger, metric.Meter, trace.Tracer, telemetryRuntime) {
	bootstrapFn := opts.bootstrap
	if bootstrapFn == nil {
		bootstrapFn = sdkotel.BootstrapCollector
	}
	tracedCtx, rt, err := bootstrapFn(context.WithoutCancel(ctx), sdkotel.CollectorConfig{
		ServiceName:            serviceName,
		Component:              componentName,
		RuntimeRole:            runtimeRole,
		LogWriter:              stderr,
		DisableGlobalProviders: opts.disableGlobalProviders,
	}, request.SDKRequest())
	if err != nil {
		logger := fallbackLogger(stderr)
		collector.LogTelemetryWarn(context.WithoutCancel(ctx), logger, "otel_bootstrap_failed", 0, 0)
		return ctx, logger, nil, nil, nil
	}
	if opts.spanProcessor != nil && rt.TracerProvider != nil {
		rt.TracerProvider.RegisterSpanProcessor(opts.spanProcessor)
	}
	claimCtx := ctx
	if sc := trace.SpanContextFromContext(tracedCtx); sc.IsValid() {
		claimCtx = trace.ContextWithSpanContext(ctx, sc)
	}
	var handle telemetryRuntime = rt
	if opts.wrapRuntime != nil {
		handle = opts.wrapRuntime(rt)
	}
	return claimCtx, rt.Logger, rt.Meter(""), rt.Tracer(""), handle
}

func fallbackLogger(stderr io.Writer) *slog.Logger {
	b, err := telemetrycontract.NewBootstrap(serviceName)
	if err != nil {
		return nil
	}
	return telemetrycontract.NewLoggerWithWriter(b, componentName, runtimeRole, stderr)
}

func sanitizeCursorUpdate(
	ctx context.Context,
	logger *slog.Logger,
	state sdk.ResultState,
	update *scopecursor.Update,
) *scopecursor.Update {
	if err := scopecursor.ValidateUpdate(update); err != nil {
		scopecursor.LogDecisionContext(ctx, logger, scopecursor.DecisionIgnoredInvalid, scopecursor.InvalidReasonBoundsExceeded)
		if state == sdk.ResultComplete || state == sdk.ResultPartial {
			return collector.UnconfirmedCursorUpdate()
		}
		return nil
	}
	return update
}

// writeResult encodes the claim result with its optional host scope cursor.
// A cursor that fails wire validation is never sent as-is: the host would
// reject the whole result. On a committed complete or partial result, it is
// replaced with the unconfirmed sentinel so the host clears any stale
// watermark and forces a full collection on the next claim; on unchanged,
// retryable, or terminal results, it is dropped.
func writeResult(stdout io.Writer, stderr io.Writer, result sdk.Result, update *scopecursor.Update) error {
	var logger *slog.Logger
	if stderr != nil {
		logger = fallbackLogger(stderr)
	}
	update = sanitizeCursorUpdate(context.Background(), logger, result.State, update)
	if err := scopecursor.Encode(stdout, result, update); err != nil {
		return fmt.Errorf("write result: %w", err)
	}
	return nil
}
