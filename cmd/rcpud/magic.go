package main

import (
	"encoding/binary"
	"os"
)

type BinaryType int

const (
	BinUnknown BinaryType = iota
	BinPlan9
	BinElf
)

// Magic numbers for Plan 9 a.out formats (32-bit and 64-bit)
var p9Magics = []uint32{
	0x00008031, // I386
	0x00008007, // AMD64
	0x00000183, // MIPS
	0x00000103, // PowerPC
	0x00000167, // ARM
	0x00008067, // ARM64
}

func identifyBinary(path string) (BinaryType, error) {
	f, err := os.Open(path)
	if err != nil {
		return BinUnknown, err
	}
	defer f.Close()

	header := make([]byte, 4)
	if _, err := f.Read(header); err != nil {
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

	return BinUnknown, nil
}
