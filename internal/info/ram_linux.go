package info

import (
	"fmt"
	"os"
)

func resident() uint64 {
	f, err := os.Open("/proc/self/statm")
	if err != nil {
		return 0
	}
	defer f.Close()
	var total, rss uint64
	if _, err := fmt.Fscan(f, &total, &rss); err != nil {
		return 0
	}
	return rss * uint64(os.Getpagesize())
}
