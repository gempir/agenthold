//go:build linux

package firecracker

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func fakeHost(t *testing.T, files map[string]string) {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := hostRoot
	hostRoot = root
	t.Cleanup(func() { hostRoot = old })
}

func TestReadSmapsRollupAndGuestRanges(t *testing.T) {
	fakeHost(t, map[string]string{
		"proc/42/smaps_rollup": "00400000-ffff0000 ---p 00000000 00:00 0 [rollup]\n" +
			"Rss:              742328 kB\n" +
			"Pss:              742312 kB\n" +
			"AnonHugePages:    600064 kB\n",
		"proc/42/maps": "00400000-00800000 r-xp 00000000 08:01 123 /firecracker\n" +
			"7f0000100000-7f0040100000 rw-p 00000000 00:00 0 \n" + // 1 GiB, unaligned by 1 MiB -> inward aligned
			"7f0050000000-7f0050400000 rw-p 00000000 00:00 0 \n" + // 4 MiB, below minBytes
			"7f0060000000-7f00a0000000 rw-s 00000000 00:01 456 /memfile\n", // file-backed, ignored
	})
	rss, huge, err := readSmapsRollupKB(42)
	if err != nil || rss != 742328 || huge != 600064 {
		t.Fatalf("readSmapsRollupKB = (%d, %d, %v)", rss, huge, err)
	}
	ranges, err := findGuestRAMRanges(42, 512<<20)
	if err != nil || len(ranges) != 1 {
		t.Fatalf("findGuestRAMRanges = %+v, %v", ranges, err)
	}
	if ranges[0].start != 0x7f0000200000 || ranges[0].end != 0x7f0040000000 {
		t.Fatalf("range = %#x-%#x", ranges[0].start, ranges[0].end)
	}
}

func TestCandidateCollapseChunks(t *testing.T) {
	dir := t.TempDir()
	const pageSize = 4096
	const pagesPerHuge = hugePageSize / pageSize // 512
	// Four 2 MiB chunks starting at address 0:
	// chunk 0: untouched (not present) -> skipped
	// chunk 1: sparsely present (1 of 512 4 KiB pages) -> skipped (avoids 512x amplification / fighting balloon)
	// chunk 2: densely present (>= 75% 4 KiB pages, not THP) -> candidate
	// chunk 3: fully present with KPF_THP on PFN 10 -> skipped
	pagemapData := make([]byte, 4*pagesPerHuge*8)
	// Chunk 1: only 1 page present.
	binary.LittleEndian.PutUint64(pagemapData[pagesPerHuge*8:], pagemapPresent|5)
	// Chunk 2: 400 of 512 pages present (not THP).
	for i := range 400 {
		binary.LittleEndian.PutUint64(pagemapData[(2*pagesPerHuge+i)*8:], pagemapPresent|uint64(100+i))
	}
	// Chunk 3: all 512 pages present starting at PFN 10 (marked THP).
	for i := range pagesPerHuge {
		binary.LittleEndian.PutUint64(pagemapData[(3*pagesPerHuge+i)*8:], pagemapPresent|uint64(10+i))
	}
	pmPath := filepath.Join(dir, "pagemap")
	if err := os.WriteFile(pmPath, pagemapData, 0o600); err != nil {
		t.Fatal(err)
	}
	kpfData := make([]byte, 600*8)
	binary.LittleEndian.PutUint64(kpfData[10*8:], kpfTHP)
	kpfPath := filepath.Join(dir, "kpageflags")
	if err := os.WriteFile(kpfPath, kpfData, 0o600); err != nil {
		t.Fatal(err)
	}
	pm, err := os.Open(pmPath)
	if err != nil {
		t.Fatal(err)
	}
	defer pm.Close()
	kpf, err := os.Open(kpfPath)
	if err != nil {
		t.Fatal(err)
	}
	defer kpf.Close()

	chunks, err := candidateCollapseChunks(pm, kpf, addrRange{start: 0, end: 4 * hugePageSize}, pageSize)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 1 || chunks[0].start != 2*hugePageSize || chunks[0].end != 3*hugePageSize {
		t.Fatalf("chunks = %+v, want only chunk 2", chunks)
	}
}

func TestMaxGuestMemory(t *testing.T) {
	fakeHost(t, map[string]string{"proc/meminfo": "MemTotal:        8111104 kB\nMemFree:          123 kB\n"})
	total, err := hostMemoryMB()
	if err != nil || total != 7921 {
		t.Fatalf("hostMemoryMB = %d, %v", total, err)
	}
	for total, want := range map[int64]int64{7921: 5813, 64000: 55872, 4096: 2944, 1200: 1024} {
		if got := maxGuestMemoryMB(total, 128); got != want {
			t.Errorf("host with %d MiB: guests get up to %d, want %d", total, got, want)
		}
	}
}
