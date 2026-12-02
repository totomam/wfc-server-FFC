//go:build unix

package common

import "syscall"

const oNonblock = syscall.O_NONBLOCK
