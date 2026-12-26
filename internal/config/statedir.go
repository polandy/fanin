package config

import "path/filepath"

// StateDirName is the directory next to the store where fanind keeps mirrors, sockets and hook state.
const StateDirName = "state"

// StateDir is fanind's state directory.
func (c Config) StateDir() string { return filepath.Join(filepath.Dir(c.Store), StateDirName) }
