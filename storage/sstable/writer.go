package sstable

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/oklog/ulid/v2"
	"github.com/thisisjab/logzilla/entity"
)

var (
	ErrWriterClosed = errors.New("sstable writer is closed")
)

// WriterConfig specifies parameters for creating an SSTable writer.
type WriterConfig struct {
	Dir         string
	ULID        ulid.ULID
	IndexFields [4]byte
	IndexStride int
}

// Writer writes sorted log records to an immutable SSTable file on disk.
type Writer struct {
	dir          string
	finalPath    string
	tmpPath      string
	file         *os.File
	indexFields  [4]byte
	indexStride  int
	indexEntries []IndexEntry

	currentOffset uint64
	count         uint64
	minTS         int64
	maxTS         int64
	hasPrev       bool
	prevRecord    entity.LogRecord
	closed        bool
}

// NewWriter initializes a new SSTable writer in a temporary file.
func NewWriter(cfg WriterConfig) (*Writer, error) {
	if cfg.Dir == "" {
		return nil, errors.New("sstable writer dir cannot be empty")
	}

	if cfg.ULID.Compare(ulid.ULID{}) == 0 {
		cfg.ULID = ulid.Make()
	}

	// TODO: Is this right?
	if cfg.IndexFields == [4]byte{} {
		cfg.IndexFields = [4]byte{FieldIDTimestamp, 0, 0, 0}
	}

	if err := ValidateIndexFields(cfg.IndexFields); err != nil {
		return nil, fmt.Errorf("validate index fields: %w", err)
	}

	// TODO: What is this field?
	if cfg.IndexStride <= 0 {
		cfg.IndexStride = DefaultIndexStride
	}

	if err := os.MkdirAll(cfg.Dir, 0755); err != nil {
		return nil, fmt.Errorf("create sstable dir: %w", err)
	}

	finalPath := filepath.Join(cfg.Dir, cfg.ULID.String()+".sst")
	tmpPath := filepath.Join(cfg.Dir, fmt.Sprintf("%s.sst.tmp-%d", cfg.ULID.String(), os.Getpid()))

	file, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return nil, fmt.Errorf("create temporary sstable file: %w", err)
	}

	return &Writer{
		dir:         cfg.Dir,
		finalPath:   finalPath,
		tmpPath:     tmpPath,
		file:        file,
		indexFields: cfg.IndexFields,
		indexStride: cfg.IndexStride,
	}, nil
}

// Write appends a single LogRecord to the active SSTable file.
func (w *Writer) Write(record entity.LogRecord) error {
	if w.closed {
		return ErrWriterClosed
	}

	// TODO: needs a simple documentation
	shouldEmitIndex := false
	if w.count == 0 {
		shouldEmitIndex = true
	} else if LeadingFieldChanged(w.prevRecord, record, w.indexFields[0]) {
		shouldEmitIndex = true
	} else if w.count%uint64(w.indexStride) == 0 {
		shouldEmitIndex = true
	}

	if shouldEmitIndex {
		key := BuildIndexKey(record, w.indexFields) // TODO: I don't understand what this piece of code does
		w.indexEntries = append(w.indexEntries, IndexEntry{
			Key:    key,
			Offset: w.currentOffset,
		})
	}

	data, err := EncodeRecordToBytes(record)
	if err != nil {
		return fmt.Errorf("encode record: %w", err)
	}

	n, err := w.file.Write(data)
	if err != nil {
		return fmt.Errorf("write record to disk: %w", err)
	}

	w.currentOffset += uint64(n)

	if w.count == 0 {
		w.minTS = record.Timestamp
		w.maxTS = record.Timestamp
	} else {
		if record.Timestamp < w.minTS {
			w.minTS = record.Timestamp
		}
		if record.Timestamp > w.maxTS {
			w.maxTS = record.Timestamp
		}
	}

	w.count++
	w.prevRecord = record
	w.hasPrev = true

	return nil
}

// Close finalizes the SSTable by writing the index block and footer, fsyncing,
// and atomically renaming the file into place.
func (w *Writer) Close() (*Footer, error) {
	if w.closed {
		return nil, ErrWriterClosed
	}
	w.closed = true

	// 1. Write index block
	indexStart := w.currentOffset
	indexBytes := EncodeIndexEntries(w.indexEntries)
	if len(indexBytes) > 0 {
		n, err := w.file.Write(indexBytes)
		if err != nil {
			_ = w.file.Close()
			_ = os.Remove(w.tmpPath)
			return nil, fmt.Errorf("write index block: %w", err)
		}
		w.currentOffset += uint64(n)
	}
	indexEnd := w.currentOffset

	// 2. Write 1024-byte footer
	footer := Footer{
		Version:      Version,
		IndexFields:  w.indexFields,
		IndexStart:   indexStart,
		IndexEnd:     indexEnd,
		Count:        w.count,
		MinTimestamp: w.minTS,
		MaxTimestamp: w.maxTS,
	}

	footerBytes, err := EncodeFooter(footer)
	if err != nil {
		_ = w.file.Close()
		_ = os.Remove(w.tmpPath)
		return nil, fmt.Errorf("encode footer: %w", err)
	}

	if _, err := w.file.Write(footerBytes[:]); err != nil {
		_ = w.file.Close()
		_ = os.Remove(w.tmpPath)
		return nil, fmt.Errorf("write footer: %w", err)
	}

	// 3. Fsync file contents
	if err := w.file.Sync(); err != nil {
		_ = w.file.Close()
		_ = os.Remove(w.tmpPath)
		return nil, fmt.Errorf("sync sstable file: %w", err)
	}

	if err := w.file.Close(); err != nil {
		_ = os.Remove(w.tmpPath)
		return nil, fmt.Errorf("close temporary sstable file: %w", err)
	}

	// 4. Atomic rename into final filename
	if err := os.Rename(w.tmpPath, w.finalPath); err != nil {
		_ = os.Remove(w.tmpPath)
		return nil, fmt.Errorf("rename temporary sstable file: %w", err)
	}

	// 5. Fsync directory
	if err := syncDir(w.dir); err != nil {
		return nil, fmt.Errorf("sync sstable directory: %w", err)
	}

	return &footer, nil
}

// Abort closes the temporary file and removes it from disk.
func (w *Writer) Abort() error {
	if w.closed {
		return nil
	}
	w.closed = true

	_ = w.file.Close()
	return os.Remove(w.tmpPath)
}

func syncDir(dirPath string) error {
	d, err := os.Open(dirPath)
	if err != nil {
		return fmt.Errorf("open directory for sync: %w", err)
	}
	defer d.Close()

	if err := d.Sync(); err != nil {
		return fmt.Errorf("sync directory: %w", err)
	}
	return nil
}
