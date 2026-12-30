package fsaccess

import "testing"

func TestDiskUsage(t *testing.T) {
	total, available, err := DiskUsage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if total <= 0 || available < 0 || available > total {
		t.Errorf("total %d, available %d", total, available)
	}
}
