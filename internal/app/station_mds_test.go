package app

import (
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/dhumpf/x10-ctl/internal/pb"
)

// A pair off the live station.DeviceStatus ring, 2026-12-16: same seq, and only
// the second carries the water message.
const (
	stationNoWater = "0a210a0a08ac9f3b10c3b78db101120d636861737369732d743233323018b09acfa302120330801022020802"
	stationWater   = "0a210a0a08ac9f3b10c3b78db101120d636861737369732d743233323018b09acfa302120a3080104a05088712104822020802"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecodeStationWaterFromEitherRecord(t *testing.T) {
	dry, wet := mustHex(t, stationNoWater), mustHex(t, stationWater)
	for name, recs := range map[string][][]byte{
		"water newest": {dry, wet},
		"water older":  {wet, dry},
	} {
		st, err := decodeStation(recs)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if st.WaterLevel != 2311 || st.WaterPercent != 72 || st.ErrorCode != 2048 ||
			st.StationType != 2 || st.Work != 0 || !st.Valid {
			t.Errorf("%s: got %+v", name, st)
		}
	}
}

// Without any water record the tank reads zero, it is not an error.
func TestDecodeStationNoWaterRecord(t *testing.T) {
	st, err := decodeStation([][]byte{mustHex(t, stationNoWater)})
	if err != nil || !st.Valid || st.WaterLevel != 0 || st.ErrorCode != 2048 {
		t.Errorf("got %+v, %v", st, err)
	}
}

// work is field 7 and state field 1 of the status, per the serializer.
func TestDecodeStationWorkAndState(t *testing.T) {
	hdr := pb.FieldBytes(1, pb.FieldVarint(3, 1))
	body := append(pb.FieldVarint(stationFieldState, 3), pb.FieldVarint(stationFieldWork, 4)...)
	rec := append(hdr, pb.FieldBytes(2, body)...)
	st, err := decodeStation([][]byte{rec})
	if err != nil || st.Work != 4 || st.State != 3 {
		t.Errorf("got %+v, %v", st, err)
	}
}

func TestDecodeStationRejectsHeaderless(t *testing.T) {
	if _, err := decodeStation([][]byte{pb.FieldBytes(2, pb.FieldVarint(7, 4))}); err == nil {
		t.Error("accepted records with no header")
	}
}

func mdsFrame(rec []byte) []byte {
	return append(binary.LittleEndian.AppendUint32(nil, uint32(len(rec))), rec...)
}

// A wrapped ring starts mid-record. Walking from offset 0 found nothing on the
// live station ring, where the first boundary was at 47.
func TestMdsRingRecordsSkipsTornStart(t *testing.T) {
	a, b, c := []byte("aaaa"), []byte("bbbbbb"), []byte("cc")
	torn := []byte{0xff, 0xff, 0x00, 0x7f, 0x01}
	ring := append(append(append(torn, mdsFrame(a)...), mdsFrame(b)...), mdsFrame(c)...)
	newest := len(torn) + 8 + 10
	ring = append(ring, make([]byte, 16)...)

	got := mdsRingRecords(ring, newest, 2)
	if len(got) != 2 || string(got[0]) != "bbbbbb" || string(got[1]) != "cc" {
		t.Fatalf("got %q", got)
	}
	if got := mdsRingRecords(ring, newest+1, 2); got != nil {
		t.Errorf("an offset off the chain returned %q", got)
	}
}

// A header newest offset past the copied ring is rejected at once, not walked
// one pass at a time up to billions.
func TestMdsRingRecordsRejectsBadOffset(t *testing.T) {
	ring := make([]byte, 64)
	binary.LittleEndian.PutUint32(ring[0:], 4)
	copy(ring[4:], []byte{1, 2, 3, 4})
	if got := mdsRingRecords(ring, 0, 8); len(got) != 1 {
		t.Fatalf("valid newest 0: want 1 record, got %d", len(got))
	}
	if got := mdsRingRecords(ring, 0x7fffffff, 8); got != nil {
		t.Error("out-of-range newest should return nil")
	}
	if got := mdsRingRecords(ring, -1, 8); got != nil {
		t.Error("negative newest should return nil")
	}
}
