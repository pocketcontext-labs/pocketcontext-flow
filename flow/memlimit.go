package flow

import (
	"os"
	"runtime/debug"
	"strconv"
	"strings"
)

const memMiB = int64(1 << 20)

func readMemTotalBytes() int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	return parseMemTotalBytes(string(raw))
}

func parseMemTotalBytes(meminfo string) int64 {
	for _, line := range strings.Split(meminfo, "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kb, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || kb <= 0 {
			return 0
		}
		return kb * 1024
	}
	return 0
}

// memoryLimitForDropVM computes a soft Go heap limit for constrained Drop
// microVMs (<= 2 GiB RAM) so Flow stays safely under the Linux OOM ceiling on
// 1x (256 MiB) through 8x tiers.
func memoryLimitForDropVM(memTotalBytes int64) int64 {
	if memTotalBytes <= 0 || memTotalBytes > 2048*memMiB {
		return 0
	}
	if memTotalBytes <= 384*memMiB {
		// 1x (256 MiB) tier: single Go process with embedded SQLite; keep ~80 MiB
		// headroom for kernel, tmpfs, and page cache.
		return 176 * memMiB
	}
	return (memTotalBytes * 70) / 100
}

func applyDropMemoryLimit() {
	if strings.TrimSpace(os.Getenv("GOMEMLIMIT")) != "" {
		return
	}
	if limit := memoryLimitForDropVM(readMemTotalBytes()); limit > 0 {
		debug.SetMemoryLimit(limit)
	}
}
