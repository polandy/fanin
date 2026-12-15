package doctor

import "fmt"

// CheckConfirmToken checks that the variable owner_confirm_token_env names is set and not the owner token's.
const CheckConfirmToken = "confirm-token"

// confirmToken fails when owner_confirm_token_env names a variable that is empty; unconfigured it is a failure too,
// since go and cancel answer 500 without it.
func (d *doctor) confirmToken() {
	env := d.cfg.OwnerConfirmTokenEnv
	if v := d.Getenv(env); env != "" && v != "" {
		d.secrets = append(d.secrets, v)
	}
	switch {
	case env == "":
		d.add(CheckConfirmToken, "", fmt.Errorf("owner_confirm_token_env is not set; name a variable for the confirm token, "+
			"or fanin task go and cancel answer 500"))
	case d.Getenv(env) == "":
		d.add(CheckConfirmToken, "", fmt.Errorf("$%s is empty; export the confirm token there (owner_confirm_token_env)", env))
	case d.Getenv(env) == d.Getenv(d.cfg.OwnerTokenEnv):
		d.add(CheckConfirmToken, "", fmt.Errorf("$%s holds the owner token; export a different value there", env))
	default:
		d.add(CheckConfirmToken, "", nil, "$"+env+" is set")
	}
}
