package project

import (
	"fmt"
	"syscall"
)

// Include birth time so a reused inode cannot inherit a deleted checkout's grants.
func birthToken(st *syscall.Stat_t) string {
	return fmt.Sprintf("/%d/%d", st.Birthtimespec.Sec, st.Birthtimespec.Nsec)
}
