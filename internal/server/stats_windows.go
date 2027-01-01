//go:build windows

package server

import (
	"syscall"
	"unsafe"
)

var (
	modPsapi                  = syscall.NewLazyDLL("psapi.dll")
	procGetProcessMemoryInfo  = modPsapi.NewProc("GetProcessMemoryInfo")
	modKernel32Stats          = syscall.NewLazyDLL("kernel32.dll")
	procGetProcessTimes       = modKernel32Stats.NewProc("GetProcessTimes")
)

type processMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

// sampleProcessStats reads CPU seconds and Working Set RSS bytes natively via Win32 syscall.
func sampleProcessStats(pid int) (cpuSeconds float64, rssBytes int64, ok bool) {
	if pid <= 0 {
		return 0, 0, false
	}
	const processQueryLimitedInformation = 0x1000
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return 0, 0, false
	}
	defer syscall.CloseHandle(h)

	var mem processMemoryCounters
	mem.CB = uint32(unsafe.Sizeof(mem))
	if r, _, _ := procGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&mem)), uintptr(mem.CB)); r != 0 {
		rssBytes = int64(mem.WorkingSetSize)
	}

	var creation, exit, kernel, user syscall.Filetime
	if r, _, _ := procGetProcessTimes.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&creation)),
		uintptr(unsafe.Pointer(&exit)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	); r != 0 {
		k100ns := int64(kernel.HighDateTime)<<32 | int64(kernel.LowDateTime)
		u100ns := int64(user.HighDateTime)<<32 | int64(user.LowDateTime)
		cpuSeconds = float64(k100ns+u100ns) / 1e7
	}
	return cpuSeconds, rssBytes, true
}
