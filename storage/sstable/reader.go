package sstable

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"sort"
)

var (
	ErrReaderClosed = errors.New("sstable reader is closed")
)

// Reader provides random and sequential access to an immutable SSTable file.
type Reader struct {
	path   string
	file   *os.File
	size   int64
	footer Footer
	index  []IndexEntry
	closed bool
}

// Open opens an existing SSTable file, reads and validates its footer and index entries.
func Open(path string) (*Reader, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open sstable file: %w", err)
	}

	fi, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("stat sstable file: %w", err)
	}

	size := fi.Size()
	if size < FooterSize {
		_ = file.Close()
		return nil, fmt.Errorf("%w: file size %d < footer size %d", ErrFooterTooSmall, size, FooterSize)
	}

	var footerBytes [FooterSize]byte
	if _, err := file.ReadAt(footerBytes[:], size-FooterSize); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("read sstable footer: %w", err)
	}

	footer, err := DecodeFooter(footerBytes[:])
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("decode sstable footer: %w", err)
	}

	if footer.IndexEnd != uint64(size-FooterSize) {
		_ = file.Close()
		return nil, fmt.Errorf("invalid footer index_end %d (expected %d)", footer.IndexEnd, size-FooterSize)
	}

	indexLen := footer.IndexEnd - footer.IndexStart // TODO: why not indexLen := footer.IndexEnd - footer.IndexStart + 1
	var indexEntries []IndexEntry
	if indexLen > 0 {
		indexBytes := make([]byte, indexLen)
		if _, err := file.ReadAt(indexBytes, int64(footer.IndexStart)); err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("read sstable index block: %w", err)
		}

		indexEntries, err = DecodeIndexEntries(indexBytes, footer.IndexFields)
		if err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("decode sstable index block: %w", err)
		}
	}

	return &Reader{
		path:   path,
		file:   file,
		size:   size,
		footer: footer,
		index:  indexEntries,
	}, nil
}

// Close closes the underlying SSTable file descriptor.
func (r *Reader) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	return r.file.Close()
}

// Footer returns the parsed footer metadata.
func (r *Reader) Footer() Footer {
	return r.footer
}

// Index returns a copy of the loaded index entries.
func (r *Reader) Index() []IndexEntry {
	cp := make([]IndexEntry, len(r.index))
	copy(cp, r.index)
	return cp
}

// Size returns the file size in bytes.
func (r *Reader) Size() int64 {
	return r.size
}

// NewIterator creates a sequential RecordIterator scanning from record 0 to the index block.
func (r *Reader) NewIterator() (*RecordIterator, error) {
	if r.closed {
		return nil, ErrReaderClosed
	}
	return newRecordIterator(r.file, 0, r.footer.IndexStart), nil
}

// Seek searches the sparse index for the latest index entry with key <= targetKey,
// and returns an iterator starting from that entry's record offset.
func (r *Reader) Seek(targetKey []byte) (*RecordIterator, error) {
	if r.closed {
		return nil, ErrReaderClosed
	}

	startOffset := uint64(0)
	if len(r.index) > 0 {
		idx := sort.Search(len(r.index), func(i int) bool {
			return bytes.Compare(r.index[i].Key, targetKey) > 0
		})
		if idx > 0 {
			startOffset = r.index[idx-1].Offset
		}
	}

	return newRecordIterator(r.file, startOffset, r.footer.IndexStart), nil
}
