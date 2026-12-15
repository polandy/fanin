package main

import (
	"os"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
)

// childSecrets are the variable names no child process of fanind gets (SCENARIOS SP-25): every secret the config
// names and gh's GH_TOKEN, which only the forge calls pass.
func childSecrets(cfg config.Config) []string {
	names := append(cfg.SecretEnvNames(), github.TokenVar)
	slices.Sort(names)
	return slices.Compact(names)
}

// projectForgeToken is the token of project's forge; empty when the project, its forge or the variable is unset.
func projectForgeToken(cfg config.Config, project string, getenv func(string) string) forge.Secret {
	p, ok := cfg.Project(project)
	if !ok {
		return forge.Secret{}
	}
	f := cfg.Forges[p.Forge]
	if f.TokenEnv == "" && f.TokenFile == "" {
		return forge.Secret{}
	}
	token, err := f.Token(getenv, os.ReadFile)
	if err != nil {
		return forge.Secret{}
	}
	return forge.NewSecret(token)
}

// envValue is the value of the variable name, or "" when name is unset in the config.
func envValue(getenv func(string) string, name string) string {
	if name == "" {
		return ""
	}
	return getenv(name)
}
