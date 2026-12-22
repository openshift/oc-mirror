package resources

import (
	"fmt"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

// Usage is the CPU time and peak memory of the oc-mirror process.
type Usage struct {
	MaxMemoryBytes uint64
	User           time.Duration
	System         time.Duration
}

// ProcessUsage reads the current process CPU time and peak resident memory.
func ProcessUsage() (Usage, error) {
	var usage unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_SELF, &usage); err != nil {
		return Usage{}, fmt.Errorf("read process resource use: %w", err)
	}
	return Usage{
		MaxMemoryBytes: maxRSSBytes(usage.Maxrss, runtime.GOOS),
		User:           time.Duration(usage.Utime.Nano()),
		System:         time.Duration(usage.Stime.Nano()),
	}, nil
}

// Sub returns CPU time since start. Peak memory stays the higher of the two samples.
func (usage Usage) Sub(start Usage) Usage {
	user := usage.User - start.User
	if user < 0 {
		user = 0
	}
	system := usage.System - start.System
	if system < 0 {
		system = 0
	}
	memory := usage.MaxMemoryBytes
	if start.MaxMemoryBytes > memory {
		memory = start.MaxMemoryBytes
	}
	return Usage{MaxMemoryBytes: memory, User: user, System: system}
}

// FormatWithoutCPU reports peak memory when the CPU average cannot be calculated.
func FormatWithoutCPU(usage Usage) string {
	return fmt.Sprintf("cpu average unavailable, max memory %s", formatBytes(usage.MaxMemoryBytes))
}

// Format returns the resource summary printed at the end of an oc-mirror command.
// cpu percent is the average use of one core over elapsed. 100% is about one core.
func Format(usage Usage, elapsed time.Duration) string {
	cpu := usage.User + usage.System
	percent := 0.0
	if elapsed > 0 && cpu > 0 {
		percent = float64(cpu) / float64(elapsed) * 100
	}
	return fmt.Sprintf(
		"cpu %.0f%% average (user %s, system %s), max memory %s",
		percent,
		usage.User,
		usage.System,
		formatBytes(usage.MaxMemoryBytes),
	)
}

// maxRSSBytes converts ru_maxrss to bytes.
// Darwin reports bytes. Linux and other Unix systems report kilobytes.
func maxRSSBytes(maxrss int64, goos string) uint64 {
	if maxrss <= 0 {
		return 0
	}
	if goos == "darwin" || goos == "ios" {
		return uint64(maxrss)
	}
	return uint64(maxrss) * 1024
}

func formatBytes(n uint64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case n >= gib:
		return fmt.Sprintf("%.1f GiB", float64(n)/float64(gib))
	case n >= mib:
		return fmt.Sprintf("%.0f MiB", float64(n)/float64(mib))
	case n >= kib:
		return fmt.Sprintf("%.0f KiB", float64(n)/float64(kib))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
