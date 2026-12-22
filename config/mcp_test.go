package config

import (
	"os"
	"strings"
	"testing"
)

func TestMCPIsOffUntilTheConfigTurnsItOn(t *testing.T) {
	cfg, err := parseConfig([]byte(sampleConfig))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MCP.Enabled || cfg.MCP.ListenAddress() != DefaultMCPAddress {
		t.Errorf("without [MCP]: %+v, listening at %s", cfg.MCP, cfg.MCP.ListenAddress())
	}
	cfg, err = parseConfig([]byte(sampleConfig + "\n[MCP]\nEnabled = true\nAddress = \"localhost:9001\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.MCP.Enabled || cfg.MCP.ListenAddress() != "localhost:9001" {
		t.Errorf("with it: %+v, listening at %s", cfg.MCP, cfg.MCP.ListenAddress())
	}
}

func TestMCPIsServedOnLoopbackAddressesOnly(t *testing.T) {
	for addr, want := range map[string]string{
		DefaultMCPAddress:   "",
		"localhost:9001":    "",
		"[::1]:9001":        "",
		"127.0.0.2:9001":    "",
		":9001":             "not a loopback address",
		"0.0.0.0:9001":      "not a loopback address",
		"192.168.1.20:9001": "not a loopback address",
		"crs.example:9001":  "not a loopback address",
		"9001":              "not host:port",
	} {
		cfg := Config{MCP: MCPSettings{Address: addr}}
		var got string
		for _, p := range Validate(&cfg) {
			if p.Field == "MCP.Address" {
				got = p.Message
			}
		}
		if (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("Address = %q: %q, want %q", addr, got, want)
		}
	}
}

func TestReadMCPSettingsFollowsTheFile(t *testing.T) {
	path := useTempConfig(t, "")
	if got, err := ReadMCPSettings(); err != nil || got != (MCPSettings{}) {
		t.Errorf("without a file: %+v, %v", got, err)
	}
	for contents, want := range map[string]MCPSettings{
		sampleConfig: {},
		sampleConfig + "\n[MCP]\nEnabled = true\nAddress = \"127.0.0.1:9001\"\n": {Enabled: true, Address: "127.0.0.1:9001"},
	} {
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := ReadMCPSettings(); err != nil || got != want {
			t.Errorf("settings = %+v, %v, want %+v", got, err, want)
		}
	}
	if err := os.WriteFile(path, []byte("[MCP\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadMCPSettings(); err == nil {
		t.Error("a file that doesn't parse gave no error")
	}
}

func TestUpdateRenderKeepsMCP(t *testing.T) {
	useTempConfig(t, sampleConfig+"\n[MCP]\nEnabled = true\nAddress = \"127.0.0.1:9001\"\n")
	sleep := 7
	_, cfg, err := Update{SleepDuration: &sleep}.Render()
	if err != nil {
		t.Fatal(err)
	}
	if want := (MCPSettings{Enabled: true, Address: "127.0.0.1:9001"}); cfg.MCP != want {
		t.Errorf("MCP = %+v, want %+v", cfg.MCP, want)
	}
}
