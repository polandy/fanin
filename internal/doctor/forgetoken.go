package doctor

import (
	"os"

	"github.com/polandy/fanin/internal/config"
)

// forgeToken is the forge's token from token_file or token_env.
func (d Deps) forgeToken(f config.Forge) (string, error) {
	read := d.ReadFile
	if read == nil {
		read = os.ReadFile
	}
	return f.Token(d.Getenv, read)
}

// tokenOrEmpty drops the error of a token that cannot be read: gh then runs on its own login and the auth check
// reports the failure.
func tokenOrEmpty(token string, _ error) string { return token }
