// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	sdkseed "github.com/eshu-hq/eshu-sdk/collector/seed"

	collector "github.com/eshu-hq/eshu-collector-jira"
)

const goodImage = "ghcr.io/eshu-hq/eshu-collector-jira@sha256:" +
	"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func writeFile(t *testing.T, path string, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// TestSeedWritesBinaryAndManifestAndIsIdempotent runs the seed subcommand over
// stale files twice and proves it converges on the running binary and the
// embedded manifest with the enforced modes, leaving nothing else behind.
func TestSeedWritesBinaryAndManifestAndIsIdempotent(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test binary: %v", err)
	}
	wantBinary, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "nested", "component")
	noEnv := func(string) string { return "" }
	var out bytes.Buffer
	if err := runSeed([]string{"--dest", dest}, &out, noEnv); err != nil {
		t.Fatalf("runSeed() error = %v", err)
	}
	if !strings.Contains(out.String(), "seeded collector sha256:") || !strings.Contains(out.String(), "changed=true") {
		t.Fatalf("first seed report = %q, want both files reported changed", out.String())
	}
	assertSeeded(t, dest, wantBinary, collector.ManifestYAML)

	// A run over stale files converges, and a run over converged files reports
	// nothing changed.
	writeFile(t, filepath.Join(dest, "collector"), "stale", 0o600)
	writeFile(t, filepath.Join(dest, "manifest.yaml"), "stale", 0o600)
	for i := range 2 {
		out.Reset()
		if err := runSeed([]string{"--dest", dest}, &out, noEnv); err != nil {
			t.Fatalf("re-seed error = %v", err)
		}
		assertSeeded(t, dest, wantBinary, collector.ManifestYAML)
		if changed := strings.Contains(out.String(), "changed=true"); changed != (i == 0) {
			t.Fatalf("re-seed %d report = %q, changed=%v", i, out.String(), changed)
		}
	}
	entries, err := os.ReadDir(dest)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("destination holds %d entries, want exactly collector and manifest.yaml", len(entries))
	}
}

func assertSeeded(t *testing.T, dest string, binary []byte, manifest []byte) {
	t.Helper()
	info, err := os.Stat(filepath.Join(dest, "collector"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("binary mode = %v, want 0755", info.Mode().Perm())
	}
	got, err := os.ReadFile(filepath.Join(dest, "collector"))
	if err != nil || !bytes.Equal(got, binary) {
		t.Fatalf("binary content differs from the running binary (err %v)", err)
	}
	info, err = os.Stat(filepath.Join(dest, "manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("manifest mode = %v, want 0644", info.Mode().Perm())
	}
	got, err = os.ReadFile(filepath.Join(dest, "manifest.yaml"))
	if err != nil || !bytes.Equal(got, manifest) {
		t.Fatalf("manifest content differs from the embedded manifest (err %v)", err)
	}
}

// TestSeedErrorsKeepSDKCauses proves seed failures wrap the SDK sentinels so a
// caller can classify them with errors.Is.
func TestSeedErrorsKeepSDKCauses(t *testing.T) {
	t.Parallel()

	noEnv := func(string) string { return "" }
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	writeFile(t, blocker, "x", 0o600)
	cases := []struct {
		name string
		args []string
		want error
	}{
		{"missing dest", nil, sdkseed.ErrUsage},
		{"blank dest", []string{"--dest", "  "}, sdkseed.ErrUsage},
		{"extra argument", []string{"--dest", dir, "stowaway"}, sdkseed.ErrUsage},
		{"bad image ref", []string{"--dest", filepath.Join(dir, "d"), "--image-ref", "latest"}, sdkseed.ErrInvalidImageRef},
	}
	for _, tc := range cases {
		if err := runSeed(tc.args, &bytes.Buffer{}, noEnv); !errors.Is(err, tc.want) {
			t.Errorf("%s: runSeed() error = %v, want errors.Is %v", tc.name, err, tc.want)
		}
	}
	if err := runSeed([]string{"--dest", filepath.Join(blocker, "sub")}, &bytes.Buffer{}, noEnv); err == nil {
		t.Error("seed under a regular file error = nil")
	}
}

// TestSeedStampsOnlyADigestPinnedImage proves --image-ref stamps the embedded
// manifest's one artifact image and nothing else, and that an empty reference
// leaves the manifest untouched.
func TestSeedStampsOnlyADigestPinnedImage(t *testing.T) {
	t.Parallel()

	noEnv := func(string) string { return "" }
	stamped := filepath.Join(t.TempDir(), "stamped")
	if err := runSeed([]string{"--dest", stamped, "--image-ref", goodImage}, &bytes.Buffer{}, noEnv); err != nil {
		t.Fatalf("runSeed(--image-ref) error = %v", err)
	}
	got, err := os.ReadFile(filepath.Join(stamped, "manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte("image: "+goodImage+"\n")) {
		t.Fatalf("stamped manifest lacks the image:\n%s", got)
	}
	if bytes.Contains(got, []byte("sha256:"+strings.Repeat("0", 64))) {
		t.Fatal("the placeholder digest survived stamping")
	}
	plain := filepath.Join(t.TempDir(), "plain")
	if err := runSeed([]string{"--dest", plain}, &bytes.Buffer{}, noEnv); err != nil {
		t.Fatalf("runSeed() error = %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(plain, "manifest.yaml")); err != nil || !bytes.Equal(got, collector.ManifestYAML) {
		t.Fatalf("an empty --image-ref must leave the manifest untouched (err %v)", err)
	}
}

func TestEmbeddedManifestMatchesTheRepositoryManifest(t *testing.T) {
	t.Parallel()

	onDisk, err := os.ReadFile(filepath.Join("..", "..", "manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(onDisk, collector.ManifestYAML) {
		t.Fatal("embedded manifest differs from manifest.yaml")
	}
}

// TestSeedFromTheBuiltBinary builds the real static binary and runs its seed
// subcommand, proving the init-container contract end to end: the seeded
// collector is byte-identical to the running binary and the manifest is the
// embedded one, with no shell involved.
func TestSeedFromTheBuiltBinary(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the collector binary")
	}
	t.Parallel()

	dir := t.TempDir()
	binary := filepath.Join(dir, "collector-built")
	build := exec.CommandContext(context.Background(), "go", "build", "-trimpath", "-o", binary, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build error = %v\n%s", err, output)
	}
	dest := filepath.Join(dir, "home", "component")
	seedCmd := exec.CommandContext(context.Background(), binary, "seed", "--dest", dest, "--image-ref", goodImage)
	if output, err := seedCmd.CombinedOutput(); err != nil {
		t.Fatalf("seed error = %v\n%s", err, output)
	}
	built, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	seeded, err := os.ReadFile(filepath.Join(dest, "collector"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(built, seeded) {
		t.Fatal("seeded collector differs from the running binary")
	}
	manifest, err := os.ReadFile(filepath.Join(dest, "manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(manifest, []byte(goodImage)) {
		t.Fatalf("seeded manifest lacks the stamped image:\n%s", manifest)
	}
	// The seeded binary is itself runnable: it rejects empty stdin without a shell.
	run := exec.CommandContext(context.Background(), filepath.Join(dest, "collector"))
	run.Stdin = strings.NewReader("")
	if err := run.Run(); err == nil {
		t.Fatal("seeded collector accepted empty stdin")
	}
}

func TestSeedImageRefFlagWinsOverEnvironment(t *testing.T) {
	t.Parallel()

	envRef := "ghcr.io/env/jira@sha256:" + strings.Repeat("e", 64)
	flagRef := "ghcr.io/flag/jira@sha256:" + strings.Repeat("f", 64)
	run := func(t *testing.T, args []string, env string) (string, error) {
		t.Helper()
		dest := filepath.Join(t.TempDir(), "component")
		var out bytes.Buffer
		err := runSeed(append([]string{"--dest", dest}, args...), &out, func(key string) string {
			if key == sdkseed.ImageRefEnv {
				return env
			}
			return ""
		})
		if err != nil {
			return "", err
		}
		manifest, readErr := os.ReadFile(filepath.Join(dest, "manifest.yaml"))
		if readErr != nil {
			t.Fatal(readErr)
		}
		return string(manifest), nil
	}
	if got, err := run(t, nil, envRef); err != nil || !strings.Contains(got, envRef) {
		t.Fatalf("env only: err=%v, want the environment reference stamped", err)
	}
	if got, err := run(t, []string{"--image-ref", flagRef}, envRef); err != nil || !strings.Contains(got, flagRef) || strings.Contains(got, envRef) {
		t.Fatalf("flag and env: err=%v, want the flag to win", err)
	}
	if got, err := run(t, nil, ""); err != nil || !strings.Contains(got, strings.Repeat("0", 64)) {
		t.Fatalf("empty env: err=%v, want the repository placeholder unchanged", err)
	}
	if _, err := run(t, nil, "  "); err == nil {
		t.Fatal("a blank but non-empty environment reference must fail, not be ignored")
	}
	if _, err := run(t, nil, "not-a-digest-ref"); err == nil {
		t.Fatal("an invalid environment reference must fail, not be ignored")
	}
	if _, err := run(t, []string{"--image-ref", "ghcr.io/x:latest"}, envRef); err == nil {
		t.Fatal("an invalid flag reference must fail even when the environment is valid")
	}
	if _, err := run(t, []string{"--image", flagRef}, ""); err == nil {
		t.Fatal("the old --image flag must no longer be accepted")
	}
}
