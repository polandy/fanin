package config

import (
	"errors"
	"fmt"
	"strings"
)

// Forge is a code forge; TokenEnv names the variable that holds its token, TokenFile the file that does (exactly
// one is set; the file is re-read on every reload, SCENARIOS CR-13).
type Forge struct {
	Kind      string `yaml:"kind"`
	URL       string `yaml:"url,omitempty"`
	TokenEnv  string `yaml:"token_env,omitempty"`
	TokenFile string `yaml:"token_file,omitempty"`
}

// ErrTokenFile is a token_file that cannot be read or holds no token (SCENARIOS CR-14).
var ErrTokenFile = errors.New("config: token_file unusable")

// Token returns the forge's token: the trimmed content of token_file, else the value of token_env; an unset
// variable gives "" and no error, a file that is unreadable or empty is ErrTokenFile.
func (f Forge) Token(getenv func(string) string, readFile func(string) ([]byte, error)) (string, error) {
	if f.TokenFile == "" {
		return getenv(f.TokenEnv), nil
	}
	b, err := readFile(f.TokenFile)
	if err != nil {
		return "", fmt.Errorf("%w: read %s: %w; create the file or fix token_file in forges.yaml", ErrTokenFile, f.TokenFile, err)
	}
	token := strings.TrimSpace(string(b))
	if token == "" {
		return "", fmt.Errorf("%w: %s is empty; write the forge token into it", ErrTokenFile, f.TokenFile)
	}
	return token, nil
}
