package sstable

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"uuid"

	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
	"github.com/thisisjab/logzilla/entity"
)

func TestReader_RoundtripAndSeek(t *testing.T) {
	dir := t.TempDir()
	fileULID := ulid.Make()

	writer, err := NewWriter(WriterConfig{
		Dir:         dir,
		ULID:        fileULID,
		IndexFields: [4]byte{FieldIDTimestamp, 0, 0, 0},
		IndexStride: 16,
	})
	require.NoError(t, err)

	nodeID := uuid.MustParse("22222222-3333-4444-5555-666666666666")
	const numRecords = 200
	createdRecords := make([]entity.LogRecord, numRecords)

	for i := 0; i < numRecords; i++ {
		rec := entity.New(
			ulid.Make(),
			nodeID,
			"node-prod",
			"nginx-access",
			int64(1_000_000+i*100),
			entity.LevelInfo,
			fmt.Sprintf("HTTP GET /api/v1/resource/%d", i),
			map[string]any{"req_id": int64(i), "valid": true},
			fmt.Sprintf("127.0.0.1 - [%d] GET /api/v1/resource/%d", i, i),
		)
		createdRecords[i] = rec
		require.NoError(t, writer.Write(rec))
	}

	_, err = writer.Close()
	require.NoError(t, err)

	sstPath := filepath.Join(dir, fileULID.String()+".sst")
	reader, err := Open(sstPath)
	require.NoError(t, err)
	defer reader.Close()

	require.Equal(t, uint64(numRecords), reader.Footer().Count)
	require.Equal(t, createdRecords[0].Timestamp, reader.Footer().MinTimestamp)
	require.Equal(t, createdRecords[numRecords-1].Timestamp, reader.Footer().MaxTimestamp)
	require.Positive(t, reader.Size())

	// Verify sparse index has expected entries (record 0 + every 16 records)
	indexEntries := reader.Index()
	require.NotEmpty(t, indexEntries)

	t.Run("sequential scan NewIterator", func(t *testing.T) {
		it, err := reader.NewIterator()
		require.NoError(t, err)

		readCount := 0
		for it.Next() {
			rec := it.Record()
			expected := createdRecords[readCount]
			require.Equal(t, expected.Timestamp, rec.Timestamp)
			require.Equal(t, expected.ID, rec.ID)
			require.Equal(t, expected.Message, rec.Message)
			require.Equal(t, expected.Metadata["req_id"], rec.Metadata["req_id"])
			if readCount == 0 {
				require.Equal(t, uint64(0), it.Offset())
			} else {
				require.Positive(t, it.Offset())
			}
			readCount++
		}
		require.NoError(t, it.Err())
		require.Equal(t, numRecords, readCount)
	})

	t.Run("seek exact timestamp", func(t *testing.T) {
		targetIndex := 50
		targetTS := createdRecords[targetIndex].Timestamp
		targetKey := BuildIndexKey(createdRecords[targetIndex], reader.Footer().IndexFields)

		it, err := reader.Seek(targetKey)
		require.NoError(t, err)

		found := false
		for it.Next() {
			if it.Record().Timestamp == targetTS {
				found = true
				require.Equal(t, createdRecords[targetIndex].ID, it.Record().ID)
				break
			}
		}
		require.NoError(t, it.Err())
		require.True(t, found, "target record must be found starting from sparse index offset")
	})

	t.Run("seek timestamp before first record", func(t *testing.T) {
		var scratch [8]byte
		// timestamp 0 < minTS (1_000_000)
		it, err := reader.Seek(scratch[:])
		require.NoError(t, err)

		require.True(t, it.Next())
		require.Equal(t, createdRecords[0].Timestamp, it.Record().Timestamp)
	})
}

func TestReader_BitRotCorruption(t *testing.T) {
	dir := t.TempDir()
	fileULID := ulid.Make()

	writer, err := NewWriter(WriterConfig{
		Dir:  dir,
		ULID: fileULID,
	})
	require.NoError(t, err)

	rec := entity.New(ulid.Make(), uuid.New(), "n", "c", 100, entity.LevelInfo, "valid message", nil, "raw")
	require.NoError(t, writer.Write(rec))
	_, err = writer.Close()
	require.NoError(t, err)

	sstPath := filepath.Join(dir, fileULID.String()+".sst")
	data, err := os.ReadFile(sstPath)
	require.NoError(t, err)

	// Corrupt a byte in the first data record
	data[10] ^= 0xFF
	require.NoError(t, os.WriteFile(sstPath, data, 0644))

	reader, err := Open(sstPath)
	require.NoError(t, err)
	defer reader.Close()

	it, err := reader.NewIterator()
	require.NoError(t, err)

	require.False(t, it.Next())
	require.Error(t, it.Err())
	require.ErrorIs(t, it.Err(), ErrRecordCorrupt)
}

func TestReader_Errors(t *testing.T) {
	t.Run("non-existent file", func(t *testing.T) {
		_, err := Open("/path/does/not/exist.sst")
		require.Error(t, err)
	})

	t.Run("file smaller than footer", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "small.sst")
		require.NoError(t, os.WriteFile(path, []byte("too small"), 0644))

		_, err := Open(path)
		require.ErrorIs(t, err, ErrFooterTooSmall)
	})

	t.Run("corrupt footer magic", func(t *testing.T) {
		dir := t.TempDir()
		writer, err := NewWriter(WriterConfig{Dir: dir})
		require.NoError(t, err)
		_, err = writer.Close()
		require.NoError(t, err)

		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		path := filepath.Join(dir, entries[0].Name())

		data, err := os.ReadFile(path)
		require.NoError(t, err)

		// Overwrite magic
		copy(data[len(data)-8:], "BADMAGIC")
		require.NoError(t, os.WriteFile(path, data, 0644))

		_, err = Open(path)
		require.ErrorIs(t, err, ErrFooterBadMagic)
	})

	t.Run("operations after reader closed", func(t *testing.T) {
		dir := t.TempDir()
		writer, err := NewWriter(WriterConfig{Dir: dir})
		require.NoError(t, err)
		_, err = writer.Close()
		require.NoError(t, err)

		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		path := filepath.Join(dir, entries[0].Name())

		reader, err := Open(path)
		require.NoError(t, err)
		require.NoError(t, reader.Close())

		_, err = reader.NewIterator()
		require.ErrorIs(t, err, ErrReaderClosed)

		_, err = reader.Seek([]byte{1})
		require.ErrorIs(t, err, ErrReaderClosed)
	})
}
