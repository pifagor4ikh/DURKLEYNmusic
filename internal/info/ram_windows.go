package info

import (
	"syscall"
	"unsafe"
)

var memoryInfo = syscall.NewLazyDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

func resident() uint64 {
	// PROCESS_MEMORY_COUNTERS использует SIZE_T для счётчиков памяти.
	var counters struct {
		Size, Faults     uint32
		Peak, WorkingSet uintptr
		Other            [6]uintptr
	}
	counters.Size = uint32(unsafe.Sizeof(counters))
	handle, err := syscall.GetCurrentProcess()
	if err != nil || memoryInfo.Find() != nil {
		return 0
	}
	ok, _, _ := memoryInfo.Call(uintptr(handle), uintptr(unsafe.Pointer(&counters)), uintptr(counters.Size))
	if ok == 0 {
		return 0
	}
	return uint64(counters.WorkingSet)
}
