package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

type BinaryType int

const (
	BinUnknown BinaryType = iota
	BinPlan9
	BinElf
)

// Magic numbers for Plan 9 a.out formats (Big Endian)
// Derived from 9front sys/include/a.out.h macros
var p9Magics = []uint32{
	0x00000107, // 68020 (2.out)
	0x000001EB, // 386 (8.out)
	0x00008031, // 386 (alternate/historical)
	0x00000247, // 960
	0x000002AB, // Sparc (k.out)
	0x00000407, // MIPS BE (v.out)
	0x00000517, // MIPS 4k BE (4.out)
	0x00000647, // ARM (5.out)
	0x000006EB, // PowerPC (q.out)
	0x00000797, // MIPS 4k LE (0.out)
	0x0000084B, // Alpha
	0x00000907, // MIPS LE (0.out)
	0x000009CB, // Sparc64 (u.out)
	0x00008A97, // AMD64 (6.out)
	0x00008B6B, // PowerPC64 (9.out)
	0x00008C47, // ARM64 (7.out)
}

func identifyBinary(path string) (BinaryType, error) {
	// Read the path we were given. This is the normal case, including files
	// reached through a -mount.
	f, err := os.Open(path)
	if err == nil {
		defer f.Close()
		return identifyFromFile(f)
	}

	// binfmt_misc's optional 'O' flag passes the open binary on fd 3. Use it
	// only as a fallback: os.NewFile succeeds for any fd number (including a
	// closed one), and a supervisor may have left an unrelated fd 3 open.
	if fd := os.NewFile(3, "binfmt_fd"); fd != nil {
		if fi, serr := fd.Stat(); serr == nil && fi.Mode().IsRegular() {
			defer fd.Close()
			return identifyFromFile(fd)
		}
	}
	return BinUnknown, err
}

func identifyFromFile(f io.ReadSeeker) (BinaryType, error) {
	if _, err := f.Seek(0, 0); err != nil {
		return BinUnknown, err
	}

	header := make([]byte, 4)
	if _, err := io.ReadFull(f, header); err != nil {
		return BinUnknown, err
	}

	// Check ELF
	if string(header) == "\x7fELF" {
		return BinElf, nil
	}

	// Check Plan 9 (Big Endian)
	magic := binary.BigEndian.Uint32(header)
	for _, m := range p9Magics {
		if magic == m {
			return BinPlan9, nil
		}
	}

	return BinUnknown, fmt.Errorf("unknown magic: 0x%08x", magic)
}
