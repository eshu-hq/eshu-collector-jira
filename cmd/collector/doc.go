// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command collector is the Eshu Jira collector entrypoint. With no arguments
// (or --sdk-stdio) it serves one claim: it reads one collector-sdk/v1alpha1
// request from stdin, bootstraps OpenTelemetry via eshu-sdk/otel
// (W3C trace context extraction, ManualReader metrics attached to
// Result.Telemetry within MaxResultBytes, bracketed jira.observe/jira.fetch
// spans, and canonical JSON logs on stderr), and writes one single-document
// JSON result to stdout with an optional top-level "cursor" object. With the
// seed subcommand it writes its own binary and manifest into a directory so an
// init container can install the component without a shell.
package main
