package hostload

import "os"

// Host is the reader of the host this binary runs on.
func Host() Reader {
	return LinuxReader{FS: os.DirFS("/"), Statfs: statfs, PageSize: os.Getpagesize()}
}
