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

func TestWriter_BasicWriteAndClose(t *testing.T) {
	dir := t.TempDir()
	fileULID := ulid.Make()

	writer, err := NewWriter(WriterConfig{
		Dir:         dir,
		ULID:        fileULID,
		IndexFields: [4]byte{FieldIDTimestamp, 0, 0, 0},
		IndexStride: 10,
	})
	require.NoError(t, err)

	nodeID := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	const numRecords = 25

	for i := 0; i < numRecords; i++ {
		rec := entity.New(
			ulid.Make(),
			nodeID,
			"node-1",
			"collector-1",
			int64(1000+i*10),
			entity.LevelInfo,
			fmt.Sprintf("message %d", i),
			map[string]any{"index": int64(i)},
			fmt.Sprintf("raw %d", i),
		)
		err := writer.Write(rec)
		require.NoError(t, err)
	}

	footer, err := writer.Close()
	require.NoError(t, err)
	require.NotNil(t, footer)
	require.Equal(t, uint64(numRecords), footer.Count)
	require.Equal(t, int64(1000), footer.MinTimestamp)
	require.Equal(t, int64(1000+(numRecords-1)*10), footer.MaxTimestamp)

	// Final file must exist
	finalPath := filepath.Join(dir, fileULID.String()+".sst")
	require.FileExists(t, finalPath)

	// No temporary files left behind
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, fileULID.String()+".sst", entries[0].Name())

	// Re-calling Write or Close after closed returns error
	require.ErrorIs(t, writer.Write(entity.LogRecord{}), ErrWriterClosed)
	_, err = writer.Close()
	require.ErrorIs(t, err, ErrWriterClosed)
}

func TestWriter_EmptyTable(t *testing.T) {
	dir := t.TempDir()
	fileULID := ulid.Make()

	writer, err := NewWriter(WriterConfig{
		Dir:  dir,
		ULID: fileULID,
	})
	require.NoError(t, err)

	footer, err := writer.Close()
	require.NoError(t, err)
	require.Equal(t, uint64(0), footer.Count)

	finalPath := filepath.Join(dir, fileULID.String()+".sst")
	fi, err := os.Stat(finalPath)
	require.NoError(t, err)
	require.Equal(t, int64(FooterSize), fi.Size())
}

func TestWriter_LeadingFieldChangeIndexEmission(t *testing.T) {
	dir := t.TempDir()
	writer, err := NewWriter(WriterConfig{
		Dir:         dir,
		IndexFields: [4]byte{FieldIDLevel, FieldIDTimestamp, 0, 0},
		IndexStride: 100, // Large stride, so index emission is driven by level changes
	})
	require.NoError(t, err)

	levels := []entity.LogLevel{
		entity.LevelDebug,
		entity.LevelDebug,
		entity.LevelInfo,
		entity.LevelWarn,
		entity.LevelError,
	}

	for i, lvl := range levels {
		rec := entity.New(ulid.Make(), uuid.New(), "node", "col", int64(1000+i), lvl, "msg", nil, "raw")
		require.NoError(t, writer.Write(rec))
	}

	footer, err := writer.Close()
	require.NoError(t, err)
	require.Equal(t, uint64(5), footer.Count)

	// Since level changed 4 times (debug at 0, info at 2, warn at 3, error at 4),
	// exactly 4 index entries should have been recorded.
	require.Len(t, writer.indexEntries, 4)
}

func TestWriter_Abort(t *testing.T) {
	dir := t.TempDir()
	fileULID := ulid.Make()

	writer, err := NewWriter(WriterConfig{
		Dir:  dir,
		ULID: fileULID,
	})
	require.NoError(t, err)

	err = writer.Write(entity.New(ulid.Make(), uuid.New(), "n", "c", 100, entity.LevelInfo, "m", nil, "r"))
	require.NoError(t, err)

	err = writer.Abort()
	require.NoError(t, err)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries, "temporary file should be cleaned up on abort")
}

func TestWriter_InvalidConfigs(t *testing.T) {
	t.Run("empty dir", func(t *testing.T) {
		_, err := NewWriter(WriterConfig{})
		require.Error(t, err)
	})

	t.Run("invalid index fields", func(t *testing.T) {
		_, err := NewWriter(WriterConfig{
			Dir:         t.TempDir(),
			IndexFields: [4]byte{99, 0, 0, 0},
		})
		require.Error(t, err)
	})
}
