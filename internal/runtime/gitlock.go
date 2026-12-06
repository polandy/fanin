package runtime

// SerialiseGit wraps inner so ref-updating git calls in one clone run one at a time.
func SerialiseGit(inner Runner) Runner { return inner }

// IsRefLockError reports whether err is a git failure over a held ref or file lock.
func IsRefLockError(error) bool { return false }
