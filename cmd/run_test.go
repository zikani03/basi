package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
)

func TestRunCDPEndpointEnvironment(t *testing.T) {
	t.Setenv("BASI_CDP_ENDPOINT", "wss://example.invalid/connect?token=synthetic")
	var cli struct {
		Run RunCmd `cmd:""`
	}
	parser, err := kong.New(&cli)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.Parse([]string{"run", "fixture.basi"}); err != nil {
		t.Fatal(err)
	}
	if cli.Run.CDPEndpoint != "wss://example.invalid/connect?token=synthetic" {
		t.Fatal("run command did not read BASI_CDP_ENDPOINT")
	}
}

func TestRunCDPEndpointFlagOverridesEnvironment(t *testing.T) {
	t.Setenv("BASI_CDP_ENDPOINT", "wss://example.invalid/env")
	var cli struct {
		Run RunCmd `cmd:""`
	}
	parser, err := kong.New(&cli)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.Parse([]string{"run", "fixture.basi", "--cdp-endpoint", "wss://example.invalid/flag"}); err != nil {
		t.Fatal(err)
	}
	if cli.Run.CDPEndpoint != "wss://example.invalid/flag" {
		t.Fatal("explicit flag did not take precedence")
	}
}

func TestInvalidCDPEndpointDoesNotEchoValue(t *testing.T) {
	file := filepath.Join(t.TempDir(), "fixture.basi")
	if err := os.WriteFile(file, []byte("Find \"Receipt\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run := RunCmd{File: file, CDPEndpoint: "http://example.invalid?token=synthetic-secret"}
	err := run.Run(&Globals{})
	if err == nil || strings.Contains(err.Error(), "synthetic-secret") {
		t.Fatal("invalid endpoint should be rejected without echoing its value")
	}
}
