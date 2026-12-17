package app

// Channel addressing and the protobuf subset needed to read an mds record.
// Portable half of the mds support: no syscalls, so it builds off the robot
// and is unit testable on the Mac.

import (
	"encoding/binary"
)

const (
	// MurmurHash64A, the seed mds_pub uses to turn a channel name into a
	// channel id. The low 32 bits of that id are the SysV key.
	mdsSeed = 0xc70f6907
	mdsM    = 0xc6a4a7935bd1e995
	mdsR    = 47
)

// mdsChannelKey is the SysV key for a channel name.
func mdsChannelKey(name string) uint32 {
	return uint32(mdsChannelID(name))
}

func mdsChannelID(name string) uint64 {
	b := []byte(name)
	h := uint64(mdsSeed) ^ (uint64(len(b)) * mdsM)
	n := len(b) / 8 * 8
	for i := 0; i < n; i += 8 {
		k := binary.LittleEndian.Uint64(b[i : i+8])
		k *= mdsM
		k ^= k >> mdsR
		k *= mdsM
		h ^= k
		h *= mdsM
	}
	if rest := b[n:]; len(rest) > 0 {
		for i, c := range rest {
			h ^= uint64(c) << (8 * uint(i))
		}
		h *= mdsM
	}
	h ^= h >> mdsR
	h *= mdsM
	h ^= h >> mdsR
	return h
}

// mdsRingRecords returns up to max records of a copied ring, oldest first,
// ending on the record at newest.
//
// A wrapped ring starts with the torn tail of a record that straddled the end,
// so offset 0 is not a record boundary. Records are contiguous up to newest,
// so the first start whose length chain lands exactly on newest is one.
//
// newest comes from the ring header, which the publisher writes and we do not
// control. An out-of-range value would otherwise drive the search loop up to
// that value (billions of passes for a word like 0xffffffff), so it is bounded
// to the copied ring first.
func mdsRingRecords(ring []byte, newest, max int) [][]byte {
	if newest < 0 || newest+4 > len(ring) {
		return nil
	}
	for start := 0; start <= newest; start++ {
		if out := mdsChain(ring, start, newest, max); out != nil {
			return out
		}
	}
	return nil
}

func mdsChain(ring []byte, off, newest, max int) [][]byte {
	var out [][]byte
	for off+4 <= len(ring) && off <= newest {
		n := int(binary.LittleEndian.Uint32(ring[off:]))
		if n <= 0 || off+4+n > len(ring) {
			return nil
		}
		out = append(out, ring[off+4:off+4+n])
		if len(out) > max {
			out = out[1:]
		}
		if off == newest {
			return out
		}
		off += 4 + n
	}
	return nil
}
