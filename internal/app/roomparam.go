package app

import "github.com/dhumpf/x10-ctl/internal/pb"

// enumMsg writes an enum wrapped in its own submessage, the shape used
// throughout these protos: present but empty is the zero value.
func enumMsg(num uint64, v int) []byte {
	var inner []byte
	if v != 0 {
		inner = pb.FieldVarint(1, uint64(v))
	}
	return pb.FieldBytes(num, inner)
}

// encodeCustom writes the per-room Custom fields starting at field first.
// RoomsCustom carries them at 1..5, a TimerInfo room at 6..10:
//
//	clean_type, fan, mop_mode {level = 1, corner_clean = 2}, clean_extent, clean_times
func (p RoomParams) encodeCustom(first uint64) []byte {
	out := enumMsg(first, p.CleanType)
	out = append(out, enumMsg(first+1, p.Fan)...)
	var mop []byte
	if p.MopWater != 0 {
		mop = pb.FieldVarint(1, uint64(p.MopWater))
	}
	if p.CornerClean != 0 {
		mop = append(mop, pb.FieldVarint(2, uint64(p.CornerClean))...)
	}
	out = append(out, pb.FieldBytes(first+2, mop)...)
	out = append(out, enumMsg(first+3, p.CleanExtent)...)
	if p.CleanTimes > 0 {
		out = append(out, pb.FieldVarint(first+4, uint64(p.CleanTimes))...)
	}
	return out
}
