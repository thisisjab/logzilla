package sstable

import (
	"errors"
	"fmt"
	"io"

	"github.com/thisisjab/logzilla/entity"
)

// RecordIterator streams LogRecords sequentially from an SSTable data section.
type RecordIterator struct {
	reader     *io.SectionReader
	baseOffset uint64
	currOffset uint64
	currRecord entity.LogRecord
	err        error
}

func newRecordIterator(ra io.ReaderAt, startOffset, endOffset uint64) *RecordIterator {
	size := int64(0)
	if endOffset > startOffset {
		size = int64(endOffset - startOffset)
	}
	return &RecordIterator{
		reader:     io.NewSectionReader(ra, int64(startOffset), size),
		baseOffset: startOffset,
		currOffset: startOffset,
	}
}

// Next advances the iterator to the next LogRecord. Returns false when iteration is complete or on error.
func (it *RecordIterator) Next() bool {
	if it.err != nil {
		return false
	}

	offsetBefore, err := it.reader.Seek(0, io.SeekCurrent)
	if err != nil {
		it.err = fmt.Errorf("seek iterator: %w", err)
		return false
	}

	rec, err := DecodeRecord(it.reader)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return false
		}
		it.err = fmt.Errorf("decode record at offset %d: %w", it.baseOffset+uint64(offsetBefore), err)
		return false
	}

	it.currOffset = it.baseOffset + uint64(offsetBefore)
	it.currRecord = rec
	return true
}

// Record returns the current LogRecord.
func (it *RecordIterator) Record() entity.LogRecord {
	return it.currRecord
}

// Offset returns the byte offset in the SSTable file where the current record begins.
func (it *RecordIterator) Offset() uint64 {
	return it.currOffset
}

// Err returns the error encountered during iteration, if any.
func (it *RecordIterator) Err() error {
	return it.err
}
