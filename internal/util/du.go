package util

import (
	"fmt"
	"io/fs"
	"math/bits"
	"path/filepath"
	"strconv"
	"syscall"
)

// DiskUsage is the disk space the tree at root takes, as du counts it: allocated blocks,
// folders included, a file with several links once, symlinks not followed. Like du it
// goes on past what it can't read, and gives the first such error with the total.
func DiskUsage(root string) (int64, error) {
	type inode struct{ dev, ino uint64 }
	seen := map[inode]bool{}
	var total int64
	var first error
	keep := func(err error) {
		if first == nil {
			first = err
		}
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			keep(err)
			if d == nil { // root itself can't be read
				return err
			}
			return nil // a folder that can't be listed: it was counted on the way in
		}
		info, err := d.Info() // lstat: a symlink is counted, not followed
		if err != nil {
			keep(err)
			return nil
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			keep(fmt.Errorf("%s: no stat", path))
			return nil
		}
		k := inode{uint64(st.Dev), st.Ino} //nolint:unconvert // Dev isn't uint64 everywhere
		if !seen[k] {
			seen[k] = true
			total += st.Blocks * 512
		}
		return nil
	})
	if err != nil {
		keep(err)
	}
	return total, first
}

// HumanSize is a byte count as du -h shows it: powers of 1024, rounded up, one decimal
// below 10 (1.1K, 10K, 1.0M), plain bytes below 1K.
func HumanSize(n int64) string {
	if n < 1024 {
		return strconv.FormatInt(max(n, 0), 10)
	}
	const units = "KMGTPE"
	u := uint64(n)
	for i := range len(units) {
		div := uint64(1) << (10 * (i + 1))
		hi, lo := bits.Mul64(u, 10) // u*10 can pass 64 bits; hi < 10 < div, so Div64 is safe
		q, r := bits.Div64(hi, lo, div)
		if tenths := q + min(r, 1); tenths < 100 {
			return fmt.Sprintf("%d.%d%c", tenths/10, tenths%10, units[i])
		}
		if whole := u/div + min(u%div, 1); whole < 1024 || i == len(units)-1 {
			return fmt.Sprintf("%d%c", whole, units[i])
		}
	}
	return "" // not reached: the last unit returns
}
