package sstable

import (
	"bytes"
	"testing"
	"uuid"

	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
	"github.com/thisisjab/logzilla/entity"
)

func TestIndex_BuildAndLeadingFieldChanged(t *testing.T) {
	nodeID := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	u1 := ulid.Make()
	u2 := ulid.Make()

	rec1 := entity.New(u1, nodeID, "node-a", "collector-a", 1000, entity.LevelInfo, "msg1", nil, "raw1")
	rec2 := entity.New(u2, nodeID, "node-b", "collector-b", 2000, entity.LevelError, "msg2", nil, "raw2")

	t.Run("timestamp leading field", func(t *testing.T) {
		fields := [4]byte{FieldIDTimestamp, 0, 0, 0}
		k1 := BuildIndexKey(rec1, fields)
		k2 := BuildIndexKey(rec2, fields)
		require.Len(t, k1, 8)
		require.Len(t, k2, 8)
		require.NotEqual(t, k1, k2)

		require.True(t, LeadingFieldChanged(rec1, rec2, FieldIDTimestamp))
		require.False(t, LeadingFieldChanged(rec1, rec1, FieldIDTimestamp))
	})

	t.Run("compound index with string", func(t *testing.T) {
		fields := [4]byte{FieldIDCollector, FieldIDLevel, FieldIDTimestamp, 0}
		k1 := BuildIndexKey(rec1, fields)
		// 2 (len) + 11 ("collector-a") + 1 (level) + 8 (ts) = 22 bytes
		require.Len(t, k1, 2+len("collector-a")+1+8)

		require.True(t, LeadingFieldChanged(rec1, rec2, FieldIDCollector))
		require.False(t, LeadingFieldChanged(rec1, rec1, FieldIDCollector))
	})

	t.Run("node id and ulid leading fields", func(t *testing.T) {
		require.False(t, LeadingFieldChanged(rec1, rec2, FieldIDNodeID))
		require.True(t, LeadingFieldChanged(rec1, rec2, FieldIDULID))
		require.False(t, LeadingFieldChanged(rec1, rec2, 99))
	})
}

func TestIndex_EncodeDecodeRoundtrip(t *testing.T) {
	fields := [4]byte{FieldIDLevel, FieldIDTimestamp, 0, 0}
	entries := []IndexEntry{
		{Key: []byte{byte(entity.LevelInfo), 0, 0, 0, 0, 0, 0, 10, 0}, Offset: 0},
		{Key: []byte{byte(entity.LevelInfo), 0, 0, 0, 0, 0, 0, 20, 0}, Offset: 1024},
		{Key: []byte{byte(entity.LevelError), 0, 0, 0, 0, 0, 0, 30, 0}, Offset: 2048},
	}

	encoded := EncodeIndexEntries(entries)
	require.NotEmpty(t, encoded)

	decoded, err := DecodeIndexEntries(encoded, fields)
	require.NoError(t, err)
	require.Equal(t, entries, decoded)
}

func TestIndex_DecodeCorrupt(t *testing.T) {
	fields := [4]byte{FieldIDCollector, 0, 0, 0}

	// Truncated string length prefix
	_, err := DecodeIndexEntries([]byte{0}, fields)
	require.ErrorIs(t, err, ErrCorruptIndexEntry)

	// String length claims 10 bytes but only 3 provided
	_, err = DecodeIndexEntries([]byte{0, 10, 'a', 'b', 'c'}, fields)
	require.ErrorIs(t, err, ErrCorruptIndexEntry)

	// String present but missing 8-byte offset
	var buf bytes.Buffer
	buf.Write([]byte{0, 3, 'a', 'b', 'c'}) // key
	buf.Write([]byte{1, 2, 3})             // incomplete offset
	_, err = DecodeIndexEntries(buf.Bytes(), fields)
	require.ErrorIs(t, err, ErrCorruptIndexEntry)
}
