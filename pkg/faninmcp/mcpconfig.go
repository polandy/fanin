package faninmcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
)

// MCPServerName is the fanin server's key in a run's MCP config.
const MCPServerName = "fanin"

// ErrMCPConfig is a run's MCP config that cannot be read or has no fanin server.
var ErrMCPConfig = errors.New("faninmcp: unreadable MCP config")

// MCPServer is one server of Claude Code's MCP config.
type MCPServer struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

// MCPConfig is the MCP config fanind writes for each run.
type MCPConfig struct {
	Servers map[string]MCPServer `json:"mcpServers"`
}

// RunEnv is the daemon URL, run ID, run token and rollover share a run's MCP config gives the fanin server.
type RunEnv struct {
	URL   string
	RunID string
	Token string
	// RolloverPct is 0 when the config sets none.
	RolloverPct int
}

// ReadRunEnv reads the fanin server's environment from the MCP config at path.
func ReadRunEnv(path string) (RunEnv, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return RunEnv{}, fmt.Errorf("%w: %w; pass the run's mcp.json that fanind wrote", ErrMCPConfig, err)
	}
	var cfg MCPConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return RunEnv{}, fmt.Errorf("%w: %s: %w; pass the run's mcp.json that fanind wrote", ErrMCPConfig, path, err)
	}
	s, ok := cfg.Servers[MCPServerName]
	if !ok {
		return RunEnv{}, fmt.Errorf("%w: %s has no %q server; pass the run's mcp.json that fanind wrote",
			ErrMCPConfig, path, MCPServerName)
	}
	env := RunEnv{URL: s.Env[EnvURL], RunID: s.Env[EnvRunID], Token: s.Env[EnvRunToken]}
	if v, ok := s.Env[EnvRolloverPct]; ok {
		if env.RolloverPct, err = strconv.Atoi(v); err != nil {
			return RunEnv{}, fmt.Errorf("%w: %s: %s %q is no number: %w; pass the run's mcp.json that fanind wrote",
				ErrMCPConfig, path, EnvRolloverPct, v, err)
		}
	}
	return env, nil
}
