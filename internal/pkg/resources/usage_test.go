package resources

import (
	"testing"
	"time"
)

func TestFormat(t *testing.T) {
	t.Parallel()
	usage := Usage{
		MaxMemoryBytes: 64 * 1024 * 1024,
		User:           3*time.Second + 330*time.Millisecond,
		System:         16*time.Second + 840*time.Millisecond,
	}
	got := Format(usage, 69*time.Second)
	want := "cpu 29% average (user 3.33s, system 16.84s), max memory 64 MiB"
	if got != want {
		t.Fatalf("Format() = %q, want %q", got, want)
	}
}

func TestFormatLargeMemory(t *testing.T) {
	t.Parallel()
	usage := Usage{
		MaxMemoryBytes: uint64(1.5 * 1024 * 1024 * 1024),
		User:           time.Hour,
		System:         2 * time.Minute,
	}
	got := Format(usage, 62*time.Minute)
	want := "cpu 100% average (user 1h0m0s, system 2m0s), max memory 1.5 GiB"
	if got != want {
		t.Fatalf("Format() = %q, want %q", got, want)
	}
}

func TestFormatZeroElapsed(t *testing.T) {
	t.Parallel()
	got := Format(Usage{MaxMemoryBytes: 512}, 0)
	want := "cpu 0% average (user 0s, system 0s), max memory 512 B"
	if got != want {
		t.Fatalf("Format() = %q, want %q", got, want)
	}
}

func TestMaxRSSBytes(t *testing.T) {
	t.Parallel()
	if got := maxRSSBytes(4096, "darwin"); got != 4096 {
		t.Fatalf("darwin maxrss = %d, want 4096 bytes", got)
	}
	if got := maxRSSBytes(64, "linux"); got != 64*1024 {
		t.Fatalf("linux maxrss = %d, want %d bytes", got, 64*1024)
	}
	if got := maxRSSBytes(-1, "linux"); got != 0 {
		t.Fatalf("negative maxrss = %d, want 0", got)
	}
}

func TestFormatWithoutCPU(t *testing.T) {
	t.Parallel()
	got := FormatWithoutCPU(Usage{MaxMemoryBytes: 80 * 1024 * 1024})
	want := "cpu average unavailable, max memory 80 MiB"
	if got != want {
		t.Fatalf("FormatWithoutCPU() = %q, want %q", got, want)
	}
}

func TestUsageSub(t *testing.T) {
	t.Parallel()
	start := Usage{MaxMemoryBytes: 10, User: time.Second, System: 2 * time.Second}
	end := Usage{MaxMemoryBytes: 80, User: 4 * time.Second, System: 2*time.Second + 500*time.Millisecond}
	got := end.Sub(start)
	if got.User != 3*time.Second || got.System != 500*time.Millisecond || got.MaxMemoryBytes != 80 {
		t.Fatalf("Sub() = %+v", got)
	}
}

func TestProcessUsage(t *testing.T) {
	usage, err := ProcessUsage()
	if err != nil {
		t.Fatalf("ProcessUsage() error = %v", err)
	}
	if usage.MaxMemoryBytes == 0 {
		t.Fatal("ProcessUsage() reported 0 peak memory")
	}
}
