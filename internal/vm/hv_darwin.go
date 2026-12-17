package vm

import "syscall"

func supportedHVF() bool {
	n, err := syscall.SysctlUint32("kern.hv_support")
	return err == nil && n == 1
}
